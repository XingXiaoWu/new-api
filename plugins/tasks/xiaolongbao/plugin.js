const MAX_SECONDS = 3600;

export const meta = {
  apiVersion: 1,
  key: "xiaolongbao",
  name: "Xiaolongbao",
  icon: "image",
  description: {
    en: "Waibibabu asynchronous image and video generation",
    zh: "歪比巴卜异步图片与视频生成",
  },
  version: "1.8.6",
  artifactRedirectHosts: ["xiaolongbao.ltd"],
  requiredCapabilities: ["binary-uploads@1", "managed-polling@1", "admin-lookup@1"],
  author: { name: "QuantumNous" },
  fetchMode: "per_task",
  upstreams: ["vendor"],
  baseUrl: "https://api.xiaolongbao.ltd/developer",
  usageSchema: {
    quote_credits: {
      type: "number",
      unit: "credit",
      description: { en: "Generation credit unit price", zh: "生成积分单价" },
    },
    reference_seconds: {
      type: "number",
      unit: "second",
      description: { en: "Reference video unit price", zh: "参考视频单价" },
    },
    image_count: {
      type: "number",
      unit: "count",
      description: { en: "Image generation unit price", zh: "图片生成单价" },
    },
    seconds: {
      type: "number",
      unit: "second",
      description: { en: "Video generation unit price", zh: "视频生成单价" },
    },
  },
  relay: [
    {
      incoming_path: "/v1/models",
      upstream_path: "/v1/models?type=image",
      converter: "plugin",
    },
  ],
  protocols: ["openai_image", "openai_video"],
};

function trimmed(value) {
  return String(value === undefined || value === null ? "" : value).trim();
}

function plainObject(value) {
  return value && typeof value === "object" && !Array.isArray(value) ? value : null;
}

function numberValue(value, name, min, max) {
  if (typeof value !== "number" && typeof value !== "string") throw new Error(name + " must be an integer");
  const number = Number(value);
  if (!Number.isInteger(number) || number < min || number > max) throw new Error(name + " must be an integer between " + min + " and " + max);
  return number;
}

function parseJsonObjectBody(ctx) {
  if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
  const body = plainObject(ctx.body.value);
  if (!body) throw new Error("request body must be an object");
  rejectUnsupported(body, ["assets", "asset_count", "asset_url", "asset_urls", "__fileRef"], "JSON");
  return body;
}

function actionKind(action) {
  return String(action || "")
    .toLowerCase()
    .includes("image")
    ? "image"
    : "video";
}

function idempotencyKey(ctx) {
  const publicTaskId = trimmed(ctx && ctx.publicTaskId);
  const seed = publicTaskId || String(Date.now()) + ":" + String(Math.random());
  return "new-api-" + utils.sha256("xiaolongbao:" + seed);
}

function copySupported(body, keys) {
  const result = {};
  for (const key of keys) {
    if (body[key] !== undefined && body[key] !== null && body[key] !== "") result[key] = body[key];
  }
  return result;
}

function normalizeAssetIds(value) {
  if (value === undefined || value === null) return undefined;
  if (!Array.isArray(value) || value.length === 0 || value.some((item) => typeof item !== "string" || !trimmed(item)))
    throw new Error("asset_ids must be a non-empty string array");
  if (value.length > 50) throw new Error("asset_ids must contain at most 50 items");
  return value.map(trimmed);
}

function rejectUnsupported(body, keys, kind) {
  for (const key of keys) {
    if (body[key] !== undefined && body[key] !== null && body[key] !== "") throw new Error(key + " is not supported by Waibibabu " + kind + " API");
  }
}

function normalizeVideoBody(body, model, files) {
  rejectUnsupported(
    body,
    [
      "image",
      "images",
      "image_url",
      "video_url",
      "reference_image",
      "reference_video",
      "input_reference",
      "file",
      "files",
      "negative_prompt",
      "audio",
      "seed",
      "metadata",
    ],
    "video"
  );
  if (body.size !== undefined && body.size !== null && body.size !== "") throw new Error("size is not supported for video; use resolution");
  const prompt = trimmed(body.prompt);
  const assets = normalizeAssetIds(body.asset_ids);
  if (files.length && assets) throw new Error("provide files or asset_ids, not both");
  if (!prompt && !assets && !files.length) throw new Error("prompt is required");
  if (body.mode != null && typeof body.mode !== "string") throw new Error("mode must be a video mode ID");
  const result = copySupported(body, ["prompt", "mode", "resolution", "aspect_ratio"]);
  result.model = model;
  result.mode = trimmed(result.mode) || (assets || files.length ? "reference" : "text");
  if (body.reference_seconds !== undefined) result.reference_seconds = numberValue(body.reference_seconds, "reference_seconds", 1, MAX_SECONDS);
  if (body.seconds !== undefined) result.seconds = numberValue(body.seconds, "seconds", 1, MAX_SECONDS);
  else if (body.duration !== undefined) result.seconds = numberValue(body.duration, "duration", 1, MAX_SECONDS);
  if (assets) result.asset_ids = assets;
  return result;
}

function normalizeImageBody(body, model, files) {
  rejectUnsupported(
    body,
    [
      "image",
      "images",
      "image_url",
      "video_url",
      "reference_image",
      "reference_video",
      "input_reference",
      "file",
      "files",
      "negative_prompt",
      "audio",
      "seed",
      "metadata",
    ],
    "image"
  );
  if (body.n !== undefined && numberValue(body.n, "n", 1, 128) !== 1) throw new Error("n must be 1; Waibibabu does not support image batches");
  const prompt = trimmed(body.prompt);
  if (!prompt) throw new Error("prompt is required");
  const assets = normalizeAssetIds(body.asset_ids);
  if (files.length && assets) throw new Error("provide files or asset_ids, not both");
  const result = copySupported(body, ["prompt", "mode", "size", "aspect_ratio", "resolution"]);
  result.model = model;
  result.mode = trimmed(result.mode) || (assets || files.length ? "reference" : "text");
  if (result.mode !== "text" && result.mode !== "reference") throw new Error("mode must be text or reference");
  if (assets) result.asset_ids = assets;
  if (result.mode === "reference" && !assets && !files.length) throw new Error("asset_ids are required for reference image generation");
  return result;
}

function multipartBody(ctx, kind) {
  if (!ctx.body || ctx.body.kind !== "multipart") throw new Error("JSON or multipart body required");
  const fields = ctx.body.fields || {};
  const files = ctx.body.files || [];
  if (files.length) {
    if (files.some((file) => !file.size) || files.length > 50) throw new Error("expected non-empty reference files");
    if (fields.asset_count || files.some((file) => file.field === "assets")) {
      if (files.length > 32 || files.some((file) => file.field !== "assets")) throw new Error("expected 1 to 32 assets");
      if (fields.asset_count?.[0] !== String(files.length)) throw new Error("asset_count does not match files");
    }
    const allowed = ["model", "prompt", "mode", "asset_count", "reference_seconds", "resolution", "aspect_ratio", "size", "seconds", "duration", "n"];
    if (kind === "image") allowed.push("response_format");
    if (Object.keys(fields).some((key) => !allowed.includes(key))) throw new Error("unsupported field or asset_ids mixed with files");
  } else if (fields.asset_count || fields.assets || fields.asset_url || fields.asset_urls) {
    throw new Error("missing asset files");
  }
  const result = {};
  for (const key of Object.keys(fields)) {
    const values = fields[key] || [];
    if (values.length > 1) throw new Error(key + " must be provided once");
    if (values.length) result[key] = values[0];
  }
  if (result.asset_ids !== undefined) {
    try {
      result.asset_ids = JSON.parse(result.asset_ids);
    } catch (e) {
      result.asset_ids = String(result.asset_ids).split(",").map(trimmed).filter(Boolean);
    }
  }
  if (result.metadata !== undefined) {
    try {
      result.metadata = JSON.parse(result.metadata);
    } catch (e) {
      throw new Error("metadata must be a JSON object string", { cause: e });
    }
  }
  return result;
}

function decodeGeneration(ctx, kind) {
  const multipart = ctx.body && ctx.body.kind === "multipart";
  const req = multipart ? multipartBody(ctx, kind) : parseJsonObjectBody(ctx);
  const files = ctx.body.files || [];
  const model = trimmed(ctx.model);
  const body = kind === "image" ? normalizeImageBody(req, model, files) : normalizeVideoBody(req, model, files);
  if (files.length) {
    if (body.mode === "text" || body.mode === "frames") throw new Error("a reference or frame mode ID is required");
    // Keep only the count through decoding. The host owns the file handles.
    body.asset_count = files.length;
  }
  const action = kind === "image" ? "text_to_image" : body.mode === "text" ? "text_to_video" : "reference_to_video";
  return { kind: "submit", model, action, requestBody: body };
}

const modelUUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function modelCatalog(page, kind, prefix = "歪比巴卜[模型列表] ") {
  if (!page || !Array.isArray(page.data) || page.error) throw new Error(prefix + "缺少有效的 data 列表，请检查渠道地址。");
  const models = [];
  const seen = new Set();
  for (const item of page.data) {
    // Some deployments return video entries even for ?type=image. Older lists omit type.
    if (item && item.type != null && item.type !== kind) continue;
    if (!item || typeof item.id !== "string" || !item.id.trim()) throw new Error(prefix + "上游返回的模型缺少 ID。");
    const id = item.id.trim();
    if (seen.has(id)) continue;
    seen.add(id);
    models.push({ id, name: item.name, group: item.group, modes: item.modes });
  }
  return models;
}

// Accept names and previously imported labels only when resolving a submission.
function modelAliases(models) {
  const aliases = new Map();
  for (const item of models) {
    const group = plainObject(item.group) || {};
    const variant = trimmed(group.variant_name);
    const name = typeof item.name === "string" ? item.name.trim() : "";
    const series = trimmed(group.name);
    const legacy = (name || variant).replace(/,/g, "，");
    let label = legacy;
    if (series && variant) label = (series + " / " + variant + (name ? "（" + name + "）" : "")).replace(/,/g, "，");
    if (!label || modelUUID.test(label)) label = item.id;
    const suffix = " [" + item.id + "]";
    for (const alias of [name, variant, label, legacy, label + suffix, legacy && legacy + suffix]) {
      if (!alias) continue;
      if (!aliases.has(alias)) aliases.set(alias, item.id);
      else if (aliases.get(alias) !== item.id) aliases.set(alias, null);
    }
  }
  return aliases;
}

export function convertResponse(ctx, response) {
  if (response.status === 401) return { error: { status: 401, message: "歪比巴卜模型服务鉴权失败（HTTP 401），请联系管理员检查渠道配置。" } };
  if (response.status < 200 || response.status >= 300) {
    throw new Error("歪比巴卜模型列表请求失败，HTTP " + response.status);
  }
  let page = response.body;
  if (typeof page === "string") {
    try {
      page = JSON.parse(page);
    } catch {
      throw new Error("歪比巴卜模型列表响应格式无效，请联系管理员。");
    }
  }
  const models = new Map((ctx.state?.data || []).map((item) => [item.id, item]));
  for (const { id, group } of modelCatalog(page, ctx.state ? "video" : "image")) {
    const model = models.get(id) || { id, object: "model" };
    // Group labels are only for display. Channel mappings must target the original ID.
    if (!model.metadata && typeof group?.name === "string" && group.name.trim()) {
      model.metadata = { group_name: group.name.trim() };
      if (trimmed(group.id)) model.metadata.group_id = trimmed(group.id);
      if (trimmed(group.variant_name)) model.metadata.variant_name = trimmed(group.variant_name);
    }
    models.set(id, model);
  }
  const data = Array.from(models.values());
  if (!ctx.state) return { next: { method: "GET", path: "/v1/models?type=video" }, state: { data } };
  return { body: { object: "list", data } };
}

// Optional model-sync@1. The host pins the channel and plugin version, performs
// authenticated GETs and passes {status, body} responses back in request order.
// Unlike convertResponse, synchronization must never skip a malformed entry.
const syncTypes = ["image", "video"];
const syncExpression = 'tier("request", u("quote_credits") * 0.12 / 7.3)';

function syncBody(response) {
  const body = plainObject(response?.body);
  if (response?.status !== 200 || !body || body.error || body.success === false) throw new Error("小笼包模型同步：上游请求失败或响应无效");
  return body;
}

function syncCatalog(lists) {
  if (!Array.isArray(lists) || lists.length !== syncTypes.length) throw new Error("模型目录缺失");
  const rows = new Map();
  for (const [index, response] of lists.entries()) {
    const page = syncBody(response);
    const kind = syncTypes[index];
    if (!Array.isArray(page.data) || !page.data.length || page.has_more || page.next || page.next_cursor || page.next_page || page.total_pages > 1 ||
        (page.total != null && page.total !== page.data.length)) throw new Error(kind + " 模型目录为空或不完整");
    for (const row of page.data) {
      const id = row?.id;
      if (typeof id !== "string" || !modelUUID.test(id) || id !== id.toLowerCase() || rows.has(id) || (row.type != null && row.type !== kind))
        throw new Error(kind + " 模型目录的 UUID 重复、无效或类型不符");
      rows.set(id, { id, type: kind, name: row.name, group: row.group, description: row.description, row });
    }
  }
  return [...rows.keys()].sort().map((id) => rows.get(id));
}

// Keep the catalog compiler's NFKC and family rules, but never pin a vendor UUID.
function syncFamily(row) {
  const image = row.type === "image";
  let series = (image ? row.name : row.group?.name || row.name).normalize("NFKC").trim().toLowerCase()
    .replace(/^((高?性价比|特惠|特价)[·\s-]*)+|\(一次生成\d+张\)$|[·\s-]*(高?性价比|特惠|特价)$/g, "")
    .replace(/[^a-z0-9.\u3400-\u9fff]+/g, "-").replace(/^[-.]+|[-.]+$/g, "");
  if (!series) throw new Error("缺少可用的模型系列名");
  if (image) return series + "-图片";
  const match = /^seedance-(2\.[056])(?:-(fast|flash))?$/.exec(series);
  if (match) {
    const variant = trimmed(row.group?.variant_name).toLowerCase();
    const label = match[2] || (variant.includes("flash") ? "flash" : match[1] === "2.6" ? "满血" : "标准");
    return "sd" + match[1] + "-" + label;
  }
  if (series === "可灵kling" || series === "可灵") series = "kling";
  return series + "-标准";
}

function syncAliasAllocator(previous, reserved) {
  if (!plainObject(previous)) throw new Error("缺少渠道历史别名表");
  const used = new Set();
  const highest = new Map();
  // Delisted IDs still reserve their old numbers. Only host-owned aliases belong here.
  for (const [id, alias] of Object.entries(previous)) {
    const match = typeof alias === "string" && /^([次秒]-[a-z0-9.\u3400-\u9fff-]+)-([1-9]\d*)$/.exec(alias);
    if (!modelUUID.test(id) || id !== id.toLowerCase() || !match || used.has(alias) || !Number.isSafeInteger(Number(match[2])))
      throw new Error("渠道历史别名表无效或存在冲突");
    used.add(alias);
    highest.set(match[1], Math.max(highest.get(match[1]) || 0, Number(match[2])));
  }
  for (const alias of reserved) used.add(alias);
  return (row, unit) => {
    const alias = previous[row.id];
    if (alias) {
      if (!alias.startsWith(unit + "-") || alias.includes("-图片-") !== (row.type === "image")) throw new Error("模型类型或计价单位已变更");
      return alias;
    }
    const base = unit + "-" + syncFamily(row);
    let serial = (highest.get(base) || 0) + 1;
    while (Number.isSafeInteger(serial) && used.has(base + "-" + serial)) serial++;
    if (!Number.isSafeInteger(serial)) throw new Error("模型别名序号超限");
    highest.set(base, serial);
    return base + "-" + serial;
  };
}

// Only publish known generation parameters, never raw upstream responses.
function syncCell(value) {
  return String(value).replace(/\s+/g, " ").trim().replace(/[\\|`*_\[\]<>~&]/g, (ch) => "&#" + ch.charCodeAt(0) + ";");
}

function syncTable(headers, rows) {
  const line = (cells) => "| " + cells.join(" | ") + " |";
  return [line(headers), line(headers.map(() => "---")), ...rows.map(line)].join("\n");
}

function syncMode(mode, type) {
  const id = modeID(mode);
  const labels = new Map([
    ["text", type === "image" ? "文生图" : "文生视频"], ["reference", type === "image" ? "参考图生成" : "参考素材生成"],
    ["references", "多素材参考"], ["first_frame", "首帧生成"], ["first_last_frame", "首尾帧生成"],
    ["image", "图生视频"], ["edit", "编辑"], ["extend", "续写"],
  ]);
  return labels.get(id) || syncCell(id);
}

function syncParameters(spec) {
  const params = [];
  const caps = spec.capabilities || {};
  for (const [key, label] of [["sizes", "尺寸"], ["resolutions", "分辨率"], ["aspect_ratios", "画幅"], ["default_resolution", "默认分辨率"], ["max_reference_images", "参考图上限"], ["prompt_max_characters", "提示词字数上限"]]) {
    const value = spec[key] ?? caps[key];
    if (value == null) continue;
    const values = Array.isArray(value) ? value : [value];
    if (values.some((v) => typeof v !== "string" && !Number.isFinite(v))) throw new Error("模型参数无效");
    if (values.length) params.push(label + "：" + values.map(syncCell).join("、"));
  }
  const assets = assetRules(spec.assets ?? caps.assets) || {};
  for (const [kind, label] of [["image", "参考图"], ["video", "参考视频"], ["audio", "参考音频"]]) {
    const rule = assets[kind] ?? assets[kind + "s"];
    if (!rule) continue;
    const limits = [];
    for (const [key, title, unit] of [["min_count", "至少", "个"], ["max_count", "最多", "个"], ["min_seconds", "最短", " 秒"], ["max_seconds", "最长", " 秒"], ["max_size_mb", "最大", " MB"]]) {
      if (Number.isFinite(rule[key])) limits.push(title + rule[key] + unit);
    }
    if (Array.isArray(rule.formats) && rule.formats.every((v) => typeof v === "string")) limits.push(rule.formats.map(syncCell).join("、"));
    params.push(limits.length ? label + "：" + limits.join("，") : "支持" + label);
  }
  return params;
}

// Convert decimal credits to yuan without rounding fractional prices to cents.
function syncYuan(credits) {
  const fen = 12;
  if (!Number.isFinite(credits) || credits <= 0 || !/^\d+(\.\d+)?$/.test(String(credits))) throw new Error("上游积分报价缺失或无效");
  const [whole, fraction = ""] = String(credits).split(".");
  const amount = Number(whole + fraction);
  if (!Number.isSafeInteger(amount * fen)) throw new Error("上游积分报价精度超限");
  const scale = fraction.length + 2;
  const digits = String(amount * fen).padStart(scale + 1, "0");
  const decimals = digits.slice(-scale).replace(/0+$/, "").padEnd(2, "0");
  return digits.slice(0, -scale) + "." + decimals;
}

function syncImagePrices(row, lines) {
  if ((row.price_kind != null && !["per_request", "resolution_per_request"].includes(row.price_kind)) ||
      (row.price_rules != null && (!plainObject(row.price_rules) || Object.keys(row.price_rules).length))) throw new Error("图片计价方式不明确");
  const prices = row.resolution_prices ?? {};
  if (!plainObject(prices)) throw new Error("图片分档报价无效");
  const tiers = Object.keys(prices).sort();
  if (tiers.length) {
    if (tiers.some((res) => !res.trim()) || row.resolutions?.some((res) => !tiers.includes(res))) throw new Error("图片分辨率报价缺失");
    lines.push(syncTable(["分辨率", "价格（元/次）"], tiers.map((res) => [syncCell(res), syncYuan(prices[res])])));
  } else {
    if (row.price_kind === "resolution_per_request") throw new Error("图片分档报价缺失");
    lines.push(syncYuan(row.credit_price) + " 元/次");
  }
  return "次";
}

function syncDurations(values) {
  const ranges = [];
  for (let i = 0; i < values.length; i++) {
    const start = values[i];
    while (values[i + 1] === values[i] + 1) i++;
    ranges.push(start === values[i] ? start : start + "–" + values[i]);
  }
  return ranges.join("、");
}

function syncVideoPrices(row, lines) {
  const rules = plainObject(row.price_rules);
  const kind = row.price_kind;
  if (!rules || !Object.keys(rules).length || !["per_request", "per_second", "resolution_per_request", "resolution_per_second", "resolution_matrix"].includes(kind))
    throw new Error("视频计价方式缺失或无效");
  let unit = kind === "resolution_matrix" ? null : kind.endsWith("per_request") ? "次" : "秒";
  const rates = [];
  const totalsBySpec = new Map();
  const uncovered = new Set(Object.keys(rules));
  for (const res of Object.keys(rules).sort()) {
    const rule = rules[res];
    if (!res || !["per_request", "per_second", "base_plus_second"].includes(rule?.kind)) throw new Error("未知视频计价规则");
    const current = rule.kind === "per_request" ? "次" : "秒";
    if (unit && current !== unit) throw new Error("视频计价单位冲突");
    unit = current;
    if (unit === "秒") {
      if (rule.kind !== "base_plus_second" && rule.base_credits != null && rule.base_credits !== 0) throw new Error("视频基础费与规则冲突");
      const base = rule.kind === "base_plus_second" ? syncYuan(rule.base_credits) + " 元/次 + " : "";
      rates.push([syncCell(res), base + syncYuan(rule.credits_per_second) + " 元/秒"]);
    }
  }
  // prices[resolution][seconds] already includes the whole generation. Group
  // equal totals only for the durations explicitly returned by the service.
  for (const mode of row.modes) {
    const caps = mode.capabilities || {};
    const resolutions = mode.resolutions || caps.resolutions || row.resolutions;
    const ratios = mode.aspect_ratios || caps.aspect_ratios || row.aspect_ratios;
    const durations = mode.durations || caps.durations;
    const prices = plainObject(mode.prices);
    if (!prices || !Array.isArray(resolutions) || !resolutions.length || !Array.isArray(ratios) || !ratios.length ||
        new Set(resolutions).size !== resolutions.length || Object.keys(prices).length !== resolutions.length) throw new Error("视频模式参数或价格表不完整");
    for (const res of resolutions) {
      const seconds = durations?.[res];
      const totals = plainObject(prices[res]);
      if (!Object.hasOwn(rules, res) || !totals || !Array.isArray(seconds) || !seconds.length ||
          Object.keys(totals).length !== seconds.length || new Set(seconds).size !== seconds.length) throw new Error("视频规格报价不完整");
      uncovered.delete(res);
      const groups = new Map();
      for (const n of [...seconds].sort((a, b) => a - b)) {
        if (!Number.isInteger(n) || n < 1 || n > MAX_SECONDS) throw new Error("视频时长无效");
        const credits = totals[n];
        if (!groups.has(credits)) groups.set(credits, []);
        groups.get(credits).push(n);
      }
      for (const [credits, values] of groups) {
        const price = syncYuan(credits);
        const duration = syncDurations(values);
        const key = JSON.stringify([res, duration, price]);
        if (!totalsBySpec.has(key)) totalsBySpec.set(key, { modes: [], spec: [syncCell(res), duration, price] });
        totalsBySpec.get(key).modes.push(syncMode(mode, row.type));
      }
    }
  }
  if (uncovered.size) throw new Error("视频分档报价缺失");
  if (rates.length) lines.push(syncTable(["分辨率", "计费标准"], rates));
  const totals = [...totalsBySpec.values()];
  const shared = totals.every((item) => item.modes.length === row.modes.length);
  const titles = ["分辨率", "时长（秒）", "总价（元/次）"];
  lines.push(syncTable(shared ? titles : ["模式", ...titles], totals.map(({ modes, spec }) => shared ? spec : [modes.join("、"), ...spec])));
  if (row.includes_reference_video_duration === true || row.quote?.bills_reference_seconds === true)
    lines.push("> 参考视频时长另计，按实际时长结算。");
  return unit;
}

// Project only public choices. Keep modes with missing dimensions in the list:
// clients must not borrow another mode's options or infer them from prices.
function generationOptions(row) {
  const modes = row.modes.map((mode) => {
    const result = { id: modeID(mode) };
    for (const key of ["resolutions", "aspect_ratios"]) {
      const values = mode[key] || mode.capabilities?.[key] || row[key];
      if (Array.isArray(values) && values.length && values.every((v) => typeof v === "string" && v.trim()))
        result[key] = [...new Set(values)];
    }
    const preferred = mode.default_resolution || row.default_resolution;
    if (result.resolutions?.includes(preferred)) result.default_resolution = preferred;
    if (row.type === "video" && result.resolutions) {
      // syncVideoPrices has already checked each discrete duration list.
      const durations = mode.durations || mode.capabilities?.durations;
      result.durations = Object.fromEntries(result.resolutions.map((res) => [res, durations[res]]));
    }
    return result;
  });
  if (modes.some((mode) => mode.resolutions || mode.aspect_ratios)) return { type: row.type, modes };
}

function syncItem(entry, response, allocate) {
  const body = syncBody(response);
  const row = plainObject(body.data) || body;
  if (row.error || row.id !== entry.id || row.type !== entry.type || typeof row.name !== "string" || !row.name.trim() ||
      (entry.name != null && entry.name !== row.name)) throw new Error("模型目录与详情不一致或缺少名称");
  const group = row.group === undefined ? entry.group : row.group;
  if (group != null && (!plainObject(group) || typeof group.name !== "string" || !group.name.trim() ||
      (group.variant_name != null && typeof group.variant_name !== "string"))) throw new Error("模型分组无效");
  for (const key of ["id", "name", "variant_name"]) {
    if (entry.group?.[key] != null && entry.group[key] !== group?.[key]) throw new Error("模型分组已变更");
  }
  if (!Array.isArray(row.modes) || !row.modes.length) throw new Error("缺少生成模式");
  const modes = new Set();
  const options = new Map();
  for (const mode of row.modes) {
    const id = modeID(mode);
    if (typeof id !== "string" || !/^[a-zA-Z0-9_-]{1,48}$/.test(id) || modes.has(id)) throw new Error("生成模式重复或无效");
    modes.add(id);
    const params = syncParameters(mode).join("；");
    if (!options.has(params)) options.set(params, []);
    options.get(params).push(syncMode(mode, row.type));
  }
  const lines = ["**本站价格**"];
  const unit = row.type === "image" ? syncImagePrices(row, lines) : syncVideoPrices(row, lines);
  const params = syncParameters(row);
  if (options.size === 1) {
    const [extra, names] = [...options][0];
    params.unshift("生成模式：" + names.join("、"));
    if (extra) params.push(...extra.split("；"));
  }
  lines.push("**生成参数**");
  if (params.length) lines.push([...new Set(params)].map((p) => "- " + p).join("\n"));
  if (options.size > 1) lines.push(syncTable(["生成模式", "参数与限制"], [...options].map(([p, names]) => [names.join("、"), p || "—"])));
  const alias = allocate({ ...entry, name: row.name, group }, unit);
  const item = { alias, upstream_id: row.id, billing_expr: syncExpression, description: lines.join("\n\n") };
  const choices = generationOptions(row);
  if (choices) item.generation_options = choices;
  return item;
}

// Full catalog rows carry the same pricing and capabilities as the detail
// endpoint. Fetch only summaries to avoid exhausting the vendor rate limit.
function needsDetail({ row, type }) {
  if (!row.name || !row.type || !Array.isArray(row.modes) || !row.modes.length) return true;
  if (type === "image") return row.credit_price == null && !row.resolution_prices;
  return !row.price_kind || !row.price_rules || row.modes.some((mode) => !mode?.prices);
}

// list -> details(lists) -> compile(lists, details, previous: UUID -> alias).
// The host supplies the same ordered lists to both stages. No plugin-global
// state, network calls or writes: an error anywhere rejects the entire batch.
export function modelSync({ stage, lists, details, previous, reserved = [] }) {
  if (stage === "list") return { requests: syncTypes.map((kind) => ({ path: "/v1/models?type=" + kind })) };
  const entries = syncCatalog(lists);
  const missing = entries.filter(needsDetail);
  if (stage === "details") return {
    item_count: entries.length,
    requests: missing.map(({ id }) => ({ path: "/v1/models/" + id })),
  };
  if (stage !== "compile" || !Array.isArray(details) || details.length !== missing.length) throw new Error("模型详情不完整");
  const allocate = syncAliasAllocator(previous, reserved);
  let index = 0;
  return { mirror_catalog: true, avoid_priced_aliases: true, items: entries.map((entry) => {
    const response = needsDetail(entry) ? details[index++] : { status: 200, body: entry.row };
    return syncItem(entry, response, allocate);
  }) };
}

function modeID(item) {
  return typeof item === "string" ? item : item?.id;
}

function selectMode(modes, requested, kind) {
  const exact = modes.find((item) => modeID(item) === requested);
  if (exact || kind !== "video" || requested !== "reference") return exact;
  // Some video models use the plural ID. Frame modes are never interchangeable.
  return modes.find((item) => modeID(item) === "references");
}

function unsupportedMode(prefix, requested, modes) {
  const safeID = (id) => typeof id === "string" && /^[a-zA-Z0-9_-]{1,48}$/.test(id) && !/xiaolongbao/i.test(id);
  const ids = [...new Set(modes.map(modeID).filter(safeID))];
  const available = ids.join(", ").slice(0, 160) || "未提供有效模式 ID";
  return new Error(prefix + "模型不支持当前 mode=" + (safeID(requested) ? requested : "无效值") + "，可用模式：" + available + "。请核对生成模式或更换模型。");
}

function resolveModelID(checks, model, kind, mode) {
  const page = lookup(checks, "模型列表", "/v1/models?type=" + kind);
  const prefix = "歪比巴卜[模型列表] 任务未提交：";
  const catalog = modelCatalog(page, kind, prefix);
  if (!catalog.length) throw new Error(prefix + "没有可用的 " + kind + " 模型，请检查渠道权限和模型类型。");
  let chosen = catalog.find((item) => item.id === model);
  if (!chosen) {
    const id = modelAliases(catalog).get(model);
    if (id === null) throw new Error(prefix + "存在同名模型，请将渠道模型映射到上游 UUID。");
    if (!id) throw new Error(prefix + "找不到对应的 " + kind + " 模型，请更新模型列表和渠道映射。");
    chosen = catalog.find((item) => item.id === id);
  }
  if (Array.isArray(chosen.modes) && !selectMode(chosen.modes, mode, kind)) throw unsupportedMode(prefix, mode, chosen.modes);
  return chosen.id;
}

// Console output is routed to the gateway debug log. Never log request data,
// credential-derived cache keys, URLs, response bodies or raw exceptions.
const runtimeTag = Math.random().toString(36).slice(2, 10);
let preflightSequence = 0;

function logPreflight(checks, fields) {
  try {
    console.log("xlb_preflight trace=" + checks.trace + " " + fields + " fetch_ms=" + checks.fetchMs + " total_ms=" + (Date.now() - checks.started));
  } catch {
    // Diagnostics must not change submission or retry behavior.
  }
}

// Only return known diagnostics. A raw fetch error may contain private hosts or credentials.
function lookupFailure(error) {
  const message = String(error.message || error).replace(/^utils\.fetch to \S+ failed: /, "");
  if (/ran past|used up their/i.test(message)) {
    const reason = /used up their/i.test(message) ? "budget_exhausted" : "budget_timeout";
    return { reason, hint: "预查累计超时，请检查上游响应速度和渠道代理。" };
  }
  if (/no such host|name resolution/i.test(message)) return { reason: "dns", hint: "DNS 解析失败，请检查渠道地址和服务器 DNS。" };
  if (/x509|certificate/i.test(message)) return { reason: "certificate", hint: "TLS 证书校验失败，请检查渠道域名、证书链和服务器时间。" };
  if (/TLS handshake timeout/i.test(message)) return { reason: "tls_handshake_timeout", transient: "TLS 握手超时" };
  if (/^utils\.fetch to \S+ timed out after /i.test(message)) return { reason: "fetch_timeout", transient: "上游请求超时" };
  if (/\btimeout\b|timed out|deadline exceeded/i.test(message)) return { reason: "timeout", transient: "上游请求超时" };
  if (/connection reset|unexpected EOF|broken pipe/i.test(message)) return { reason: "connection_interrupted", transient: "上游连接中断" };
  return { reason: "fetch_error", hint: "预查请求失败，请检查渠道地址、代理和 New API 的 fetch 日志。" };
}

// Client-visible, per submission. Only fixed labels, generated trace and numeric metrics belong here.
function preflightError(checks, message) {
  const mapping = checks.direct ? "UUID" : "名称";
  return new Error(message + "【预查 " + mapping + "；" + checks.steps.join("；") +
    "；请求合计 " + checks.fetchMs + "ms；trace=" + checks.trace + "】");
}

function lookup(checks, stage, path) {
  const request = { method: "GET", url: checks.baseUrl + path, headers: { Authorization: "Bearer " + checks.apiKey, Accept: "application/json" } };
  const prefix = "歪比巴卜[" + stage + "] 任务未提交：";
  let retried = false;
  for (;;) {
    const attempt = "stage=" + stage + " attempt=" + (retried ? 2 : 1);
    logPreflight(checks, "event=start " + attempt);
    const started = Date.now();
    let response, failure;
    try {
      response = utils.fetch(request);
    } catch (error) {
      failure = lookupFailure(error);
    }
    const elapsed = Math.max(0, Date.now() - started);
    const step = stage + (retried ? "重试" : "") + " " + elapsed + "ms ";
    checks.fetchMs += elapsed;
    const timing = attempt + " elapsed_ms=" + elapsed;
    if (failure) {
      checks.steps.push(step + failure.reason);
      const retrying = !failure.hint && checks.retryAvailable;
      logPreflight(checks, "event=failed " + timing + " reason=" + failure.reason + " retry=" + retrying);
      if (failure.hint) throw preflightError(checks, prefix + failure.hint);
      if (retrying) {
        checks.retryAvailable = false;
        retried = true;
        continue;
      }
      const retry = retried ? "已重试 1 次" : checks.direct ? "重试次数已用完" : "未重试，映射到模型 UUID 可预留一次重试";
      throw preflightError(checks, prefix + failure.transient + "（" + retry + "）。请检查 New API 服务器出口网络和渠道代理。");
    }
    const { body } = response;
    const status = Number.isInteger(response.status) && response.status >= 100 && response.status <= 599 ? response.status : "unknown";
    const result = status !== 200 ? "http_error" : !plainObject(body) || body.error ? "invalid_body" : "response";
    checks.steps.push(step + "HTTP " + status + (result === "invalid_body" ? " invalid_body" : ""));
    logPreflight(checks, "event=" + result + " " + timing + " status=" + status);
    if (status !== 200) {
      const hints = {
        401: "请检查渠道密钥和服务地址",
        403: "请检查渠道权限和出口 IP 白名单",
        404: "请检查渠道地址和模型 ID 映射",
        429: "上游限流，请稍后再试",
      };
      const hint = hints[status] || (status >= 500 ? "请检查上游服务和渠道代理" : "请检查上游接口配置和请求参数");
      throw preflightError(checks, prefix + "HTTP " + status + "，" + hint + "。");
    }
    if (result === "invalid_body") throw preflightError(checks, prefix + "上游未返回有效的 JSON 数据，请检查渠道地址和反向代理。");
    return plainObject(body.data) || body;
  }
}

export function buildAdminLookup({ operation, id, query }) {
  const keys = Object.keys(query);
  if (operation !== "quote" && keys.length) throw new Error("Unexpected query");
  if (operation === "balance") {
    return { path: "/v1/balance", fields: "available_credits permanent_credits limited_credits limited_credits_expires_at".split(" ") };
  }
  if (!modelUUID.test(id)) throw new Error("Invalid model ID");
  const path = "/v1/models/" + id;
  if (operation === "model") {
    return {
      path,
      fields:
        "id type name group modes capabilities assets sizes resolutions aspect_ratios max_reference_images default_resolution quote prices credit_price resolution_prices".split(
          " "
        ),
    };
  }
  if (operation !== "quote") throw new Error("Invalid operation");
  const params = keys.sort().map((name) => {
    const values = query[name];
    if (!["mode", "resolution", "seconds", "reference_seconds"].includes(name) || values.length !== 1 || !values[0] || values[0].length > 128)
      throw new Error("Invalid quote query");
    return name + "=" + encodeURIComponent(values[0]);
  });
  return {
    path: path + "/quote" + (params.length ? "?" + params.join("&") : ""),
    fields:
      "model id name calculation type mode resolution seconds reference_seconds credits_per_request min_credits max_credits bills_reference_seconds charged note".split(
        " "
      ),
  };
}

export function parseAssetUpload({ status, body }) {
  if (status !== 201 || !plainObject(body) || body.error != null || typeof body.id !== "string" || !trimmed(body.id)) throw new Error("Invalid asset receipt");
  const expiry = body.expires_at;
  const timestamp = typeof expiry === "string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(expiry);
  const expiresAt = Number.isSafeInteger(expiry) ? expiry * 1000 : timestamp ? Date.parse(expiry) : NaN;
  if (!Number.isSafeInteger(expiresAt) || expiresAt <= Date.now()) throw new Error("Invalid asset expiry");
  return { id: body.id, expiresAt };
}

function assetRules(assets) {
  if (assets == null) return null;
  if (plainObject(assets)) return assets;
  if (!Array.isArray(assets)) throw new Error("Invalid model asset rules");
  const rules = {};
  for (const entry of assets) {
    const type = typeof entry === "string" ? entry : entry?.type;
    if (!["image", "video", "audio"].includes(type)) throw new Error("Invalid model asset type");
    rules[type] = typeof entry === "string" ? true : entry;
  }
  return rules;
}

function checkCount(count, min, max) {
  if (min != null && (!Number.isInteger(min) || min < 0 || count < min)) throw new Error("Invalid asset count");
  if (max != null && (!Number.isInteger(max) || count > max)) throw new Error("Invalid asset count");
}

function allowsOptionalLastFrame(spec) {
  const caps = spec.capabilities || {};
  const rules = assetRules(spec.assets || caps.assets) || {};
  const image = rules.image ?? rules.images;
  return (image?.min_count ?? image?.min ?? caps.min_reference_images ?? caps.min_images ?? spec.min_images ?? rules.min_count) === 1;
}

function validateAssets(body, files, kind, detail, spec) {
  const frameMode = body.mode === "first_frame" || body.mode === "first_last_frame";
  const counts = { image: 0, video: 0, audio: 0 };
  const total = files.length || body.asset_ids?.length || 0;
  if ((body.mode === "text") !== (total === 0) || body.mode === "frames") throw new Error("asset_ids or files must match mode");
  checkCount(total, 0, 50);
  if (kind === "image" && detail.max_reference_images != null && total > detail.max_reference_images) throw new Error("Too many reference images");
  const caps = spec.capabilities || {};
  const limits = assetRules(spec.assets || caps.assets) || {};
  if (body.mode === "first_frame" && total !== 1) throw new Error("First frame requires one image");
  if (body.mode === "first_last_frame" && total !== 2 && !(total === 1 && allowsOptionalLastFrame(spec)))
    throw new Error("First and last frames require two images");
  let videoSeconds = 0;
  const items = files.map((file) => {
    const mime = file.mimeType;
    if (!/^(image\/(png|jpeg|webp|gif)|video\/(mp4|quicktime|webm)|audio\/(mpeg|wav|mp4|aac|ogg|flac|webm))$/.test(mime))
      throw new Error("Unsupported reference format");
    const type = mime.split("/")[0];
    if (type !== "image" && (kind === "image" || frameMode)) throw new Error("Image assets required");
    if (!(file.size > 0 && file.size <= (type === "image" ? 25 : 30) * 1048576)) throw new Error("Invalid reference file size");
    if (file.field === "assets" && ((type === "image" && counts.video) || (type !== "audio" && counts.audio)))
      throw new Error("Expected image, video, audio order");
    if (type === "video") {
      if (!Number.isFinite(file.durationSeconds) || file.durationSeconds <= 0) throw new Error("Invalid reference_seconds: missing measured video duration");
      videoSeconds += file.durationSeconds;
    }
    counts[type]++;
    return { fileRef: file.ref, path: "/v1/assets?type=" + encodeURIComponent(mime) };
  });
  if (counts.video) {
    // Quote the aggregate once, never trust a form field in place of the inspected files.
    const measured = numberValue(Math.ceil(videoSeconds), "reference_seconds", 1, MAX_SECONDS);
    if (body.reference_seconds !== undefined && body.reference_seconds !== measured) throw new Error("Invalid reference_seconds");
    body.reference_seconds = measured;
  }
  if (
    body.reference_seconds &&
    (!total ||
      frameMode ||
      (files.length && !counts.video) ||
      body.reference_seconds > (limits.video?.max_seconds ?? limits.videos?.max_seconds ?? caps.max_reference_seconds))
  )
    throw new Error("Invalid reference_seconds");
  // An existing ID carries no media metadata. Its bytes are checked by the account-bound upstream.
  if (!files.length && (kind === "image" || frameMode)) counts.image = total;
  for (const layer of [detail, detail.capabilities, spec, caps]) {
    if (!layer) continue;
    checkCount(total, layer.min_assets, layer.max_assets);
    checkCount(total, layer.material_min, layer.material_max);
    if (layer.audio_requires_image_or_video && counts.audio && !counts.image && !counts.video) throw new Error("Audio requires image or video");
    const rules = assetRules(layer.assets);
    checkCount(total, rules?.min_count, rules?.max_count);
    const typed = Array.isArray(layer.assets) || (rules && Object.keys(counts).some((type) => type in rules || type + "s" in rules));
    if (layer.allow_mixed === false && Object.values(counts).filter(Boolean).length > 1) throw new Error("Mixed assets not supported");
    if (!files.length && total && !frameMode && kind !== "image") continue;
    for (const type of Object.keys(counts)) {
      const count = counts[type];
      const rule = rules?.[type] ?? rules?.[type + "s"];
      for (const key of [type + "s", "reference_" + type + "s"]) checkCount(count, layer["min_" + key], layer["max_" + key]);
      checkCount(count, rules?.["min_" + type + "s"], rules?.["max_" + type + "s"]);
      checkCount(count, rule?.min_count, rule?.max_count);
      checkCount(count, rule?.min, typeof rule === "number" ? rule : rule?.max);
      if (rule?.required && !count) throw new Error("Missing required asset");
      if (!count) continue;
      if (
        layer["supports_" + type] === false ||
        (layer.asset_types && !layer.asset_types.includes(type)) ||
        (typed && rule == null) ||
        rule === false ||
        rule?.enabled === false
      )
        throw new Error("Unsupported asset type");
      for (let i = 0; i < files.length; i++) {
        const mime = files[i].mimeType;
        if (!mime.startsWith(type + "/")) continue;
        const extension = { "image/jpeg": "jpg", "video/quicktime": "mov", "audio/mpeg": "mp3", "audio/mp4": "m4a" }[mime];
        // An empty accept list adds no restrictions to the host's supported MIME types.
        const accept = Array.isArray(rule?.accept) && !rule.accept.length ? undefined : rule?.accept;
        for (const formats of [accept, rule?.formats, rule?.mime_types, layer[type + "_formats"]]) {
          if (
            formats != null &&
            (!Array.isArray(formats) ||
              !formats.some((item) => {
                const name = trimmed(item).toLowerCase().replace(/^\./, "");
                return name === mime || name === mime.split("/")[1] || name === extension;
              }))
          )
            throw new Error("Unsupported model asset format");
        }
        if (files[i].size > rule?.max_size_mb * 1048576) throw new Error("Asset too large");
        if (type === "image") continue;
        const item = items[i];
        const combined = rule?.sourcePlusGenerationDurationMax;
        if (combined != null && (!Number.isFinite(combined) || combined <= body.seconds)) throw new Error("Invalid combined duration");
        for (const min of [rule?.min_duration_seconds, rule?.sourceDurationMin]) {
          if (min == null) continue;
          if (!Number.isFinite(min) || min < 0) throw new Error("Invalid minimum duration");
          if (min > 0) item.minDurationSeconds = Math.max(item.minDurationSeconds ?? 0, min);
        }
        for (const max of [rule?.max_duration_seconds, rule?.sourceDurationMax, combined == null ? null : combined - body.seconds]) {
          if (max == null) continue;
          if (!Number.isFinite(max) || max <= 0) throw new Error("Invalid maximum duration");
          item.maxDurationSeconds = Math.min(item.maxDurationSeconds ?? Infinity, max);
        }
        const seconds = files[i].durationSeconds;
        if (item.minDurationSeconds > item.maxDurationSeconds || seconds < item.minDurationSeconds || seconds > item.maxDurationSeconds)
          throw new Error("Unsupported reference duration");
      }
    }
  }
  return items.length ? { idField: "asset_ids", items } : undefined;
}

// Per pooled runtime. Keep only bounded, serialized upstream metadata and opaque keys.
const detailCache = new Map();
const DETAIL_TTL_MS = 5 * 60 * 1000;
const MAX_DETAIL_ENTRIES = 64;
const MAX_DETAIL_CHARS = 32 * 1024;

function modelDetail(checks, model, kind, path) {
  // Confirmed mappings are UUIDs. A sync may run in another pooled runtime,
  // so those submissions must always validate against fresh upstream details.
  const key = checks.direct ? null : utils.sha256(JSON.stringify([checks.baseUrl, checks.apiKey, kind, model]));
  const cached = key && detailCache.get(key);
  const hit = cached && Date.now() < cached.expiresAt;
  checks.steps.push("详情缓存" + (hit ? "命中" : cached ? "过期" : "未命中"));
  logPreflight(checks, "event=cache stage=模型详情 state=" + (hit ? "hit" : cached ? "expired" : "miss"));
  if (hit) return JSON.parse(cached.json);
  if (cached) detailCache.delete(key);
  const detail = lookup(checks, "模型详情", path);
  if (detail.id !== model || detail.type !== kind || !Array.isArray(detail.modes))
    throw preflightError(checks, "歪比巴卜[模型详情] 任务未提交：模型类型或 ID 不匹配，请检查渠道映射及图片/视频类型。");
  if (!key) return detail;
  if (!detail.modes.length) {
    logPreflight(checks, "event=cache stage=模型详情 state=empty_modes");
    return detail;
  }
  const json = JSON.stringify(detail);
  if (json.length <= MAX_DETAIL_CHARS) {
    if (detailCache.size >= MAX_DETAIL_ENTRIES) detailCache.delete(detailCache.keys().next().value);
    detailCache.set(key, { json, expiresAt: Date.now() + DETAIL_TTL_MS });
    logPreflight(checks, "event=cache stage=模型详情 state=stored");
  } else {
    logPreflight(checks, "event=cache stage=模型详情 state=oversize");
  }
  return detail;
}

export function buildSubmitRequest(ctx) {
  const kind = actionKind(ctx.action);
  const body = plainObject(ctx.requestBody) || {};
  const files = ctx.files || [];
  if (body.asset_count !== undefined && body.asset_count !== files.length) throw new Error("asset files changed after decoding");
  const normalized = kind === "image" ? normalizeImageBody(body, ctx.model, files) : normalizeVideoBody(body, ctx.model, files);
  const requested = trimmed(ctx.upstreamModel) || trimmed(ctx.model);
  if (!requested) throw new Error("model is required");
  // UUID mappings skip the catalog and allow a transient lookup retry.
  const direct = modelUUID.test(requested);
  const checks = {
    baseUrl: ctx.baseUrl, apiKey: ctx.apiKey, direct, retryAvailable: direct,
    trace: runtimeTag + "-" + (++preflightSequence), started: Date.now(), fetchMs: 0, steps: [],
  };
  logPreflight(checks, "event=begin kind=" + kind + " mapping=" + (direct ? "uuid" : "name"));
  const model = direct ? requested : resolveModelID(checks, requested, kind, normalized.mode);
  if (model === "." || model === ".." || /[\\/?#%]/.test(model)) throw new Error("Invalid model ID");
  normalized.model = model;
  const path = "/v1/models/" + encodeURIComponent(model);
  const detail = modelDetail(checks, model, kind, path);
  const mode = selectMode(detail.modes, normalized.mode, kind);
  if (!mode) throw unsupportedMode("歪比巴卜[模型详情] 任务未提交：", normalized.mode, detail.modes);
  normalized.mode = modeID(mode);
  const spec = plainObject(mode) || {};
  for (const key of ["resolution", "aspect_ratio", "size"]) {
    const options = spec[key + "s"] || spec.capabilities?.[key + "s"] || detail[key + "s"];
    if (normalized[key] !== undefined && typeof normalized[key] !== "string") throw new Error("Unsupported " + key);
    if (!normalized[key] && kind === "video" && key !== "size" && Array.isArray(options)) {
      const preferred = key === "aspect_ratio" ? "16:9" : spec.default_resolution || detail.default_resolution;
      normalized[key] = options.includes(preferred) ? preferred : options[0];
    }
    if ((normalized[key] || (kind === "video" && key !== "size")) && (!Array.isArray(options) || !options.includes(normalized[key])))
      throw new Error("Unsupported " + key);
  }
  if (kind === "video") {
    const durations = (spec.durations || spec.capabilities?.durations)?.[normalized.resolution];
    if (!Array.isArray(durations) || !durations.length) throw new Error("No video durations available");
    normalized.seconds = numberValue(normalized.seconds ?? durations[0], "seconds", 1, MAX_SECONDS);
    if (!durations.includes(normalized.seconds)) throw new Error("Unsupported seconds");
  }
  const uploads = validateAssets(normalized, files, kind, detail, spec);
  const query = ["mode", "resolution", "seconds", "reference_seconds"]
    .filter((key) => normalized[key] !== undefined)
    .map((key) => key + "=" + encodeURIComponent(normalized[key]))
    .join("&");
  const quote = lookup(checks, "模型报价", path + "/quote?" + query);
  const credits = quote.credits_per_request;
  if (!Number.isFinite(credits) || credits <= 0 || quote.charged === true)
    throw preflightError(checks, "歪比巴卜[模型报价] 任务未提交：上游报价无效，请核对模型、模式和规格。");
  // The upstream enforces its balance at submission. Keep admin balance lookups available.
  // const balance = lookup(checks, "账户余额", "/v1/balance");
  // if (!Number.isFinite(balance.available_credits)) throw new Error("歪比巴卜[账户余额] 任务未提交：上游未返回有效的 available_credits。");
  // if (balance.available_credits < credits) throw new Error("歪比巴卜[账户余额] 任务未提交：上游账户积分不足，请检查渠道余额。");
  logPreflight(checks, "event=quote_valid");
  const usageData = { quote_credits: credits, billsReference: quote.bills_reference_seconds === true };
  if (kind === "video") usageData.seconds = normalized.seconds;
  if (usageData.billsReference && normalized.reference_seconds) usageData.reference_seconds = normalized.reference_seconds;
  delete normalized.reference_seconds;
  const headers = {
    Authorization: "Bearer " + ctx.apiKey,
    "Content-Type": "application/json",
    Accept: "application/json",
    "Idempotency-Key": idempotencyKey(ctx),
  };
  return {
    url: ctx.baseUrl + (kind === "image" ? "/v1/images" : "/v1/videos"),
    method: "POST",
    headers: headers,
    body: normalized,
    uploads,
    usageData,
    action: ctx.action,
    rewriteModel: model,
  };
}

export function parseSubmitResponse(ctx, resp) {
  const body = plainObject(resp.body) || {};
  const taskId = trimmed(body.id || body.task_id);
  if (!taskId) throw new Error(taskError(body, resp.statusCode));
  const parsed = parseResult(ctx, body.status || body.stage || body.error ? body : { ...body, status: "submitted" }, resp, false);
  const taskData =
    ctx.files?.length && !body.status && !body.stage && !body.error ? { id: taskId } : { status: parsed.status, stage: parsed.state.pauseStage || undefined };
  const result = { taskId, taskData, state: parsed.state };
  if (parsed.status === "FAILURE") {
    Object.assign(taskData, parsed.taskData);
    result.immediate = { status: "FAILURE", reason: parsed.reason, progress: "100%" };
  } else if (parsed.status === "SUCCESS" && actionKind(ctx.action) === "video") {
    const facts = extractUsageOnComplete({ state: parsed.state, action: ctx.action }, parsed, body);
    Object.assign(taskData, parsed.taskData);
    taskData.seconds = facts.seconds;
    taskData.reference_seconds = facts.reference_seconds;
    result.immediate = { status: "SUCCESS", progress: "100%" };
  }
  // Image content needs a durable artifact index. The host discards immediate image data.
  return result;
}

function countValidImages(images) {
  if (!Array.isArray(images) || images.length === 0 || images.length > 100) return undefined;
  let count = 0;
  for (const image of images) {
    const item = plainObject(image);
    if (!item || ((!Number.isInteger(item.index) || item.index < 0) && !trimmed(item.download_url || item.url || item.b64_json))) return undefined;
    count += 1;
  }
  return count;
}

export function extractUsage(ctx) {
  const request = ctx.usageData || ctx.requestBody || {};
  const facts = {};
  if (actionKind(ctx.action) === "image") facts.image_count = 1;
  else if (request.seconds !== undefined || request.duration !== undefined)
    facts.seconds = numberValue(request.seconds ?? request.duration, "seconds", 1, MAX_SECONDS);
  // Legacy ratios are multiplied together. The quote is already a per-request total.
  if (ctx.usagePurpose === "facts" && ctx.usageData) {
    facts.quote_credits = request.quote_credits;
    if (request.reference_seconds) facts.reference_seconds = request.reference_seconds;
  }
  return facts;
}

export function extractUsageOnComplete(task, taskResult, body) {
  const value = plainObject(body) || {};
  const facts = {};
  const imageCount = countValidImages(value.images);
  if (imageCount !== undefined) facts.image_count = imageCount;
  const seconds = value.seconds ?? value.duration;
  if (Number.isInteger(seconds) && seconds >= 1 && seconds <= MAX_SECONDS) facts.seconds = seconds;
  if (task.state?.usage?.billsReference && Number.isInteger(value.reference_seconds) && value.reference_seconds >= 1 && value.reference_seconds <= MAX_SECONDS)
    facts.reference_seconds = value.reference_seconds;
  return facts;
}

export function buildQueryRequest(ctx) {
  const kind = actionKind(ctx.action);
  return {
    url: ctx.baseUrl + "/v1/tasks/" + encodeURIComponent(ctx.taskId),
    fallbackURL: ctx.baseUrl + (kind === "image" ? "/v1/images/" : "/v1/videos/") + encodeURIComponent(ctx.taskId),
    method: "GET",
    headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json", "Cache-Control": "no-store" },
  };
}

// Only recognized content rejections can carry user-facing advice. Treat saved
// snapshots as untrusted too: older versions may contain raw provider data.
function copyrightError(value) {
  const error = value.error;
  const message = trimmed(typeof error === "string" ? error : error?.message) || trimmed(value.message);
  const code = trimmed(error?.code) || trimmed(value.code) || message;
  const audio = code === "AUDIO_COPYRIGHT_REJECTED";
  if (!audio && code !== "COPYRIGHT_REJECTED") return null;
  const fallback = audio
    ? "歪比巴卜音频可能涉及版权限制，请移除音频或换用有授权的音频。"
    : "歪比巴卜内容可能涉及版权限制，请修改提示词或换用有授权的素材。";
  // Exclude identifiers, credentials, URLs, provider details and billing text.
  const safe = message.length <= 300 && /版权|著作权/.test(message) &&
    /^[\u4e00-\u9fff，。！？、；：“”‘’（） ,.!?]+$/.test(message) &&
    !/小[笼籠]包|密钥|令牌|凭据|账号|账户|渠道|上游|积分|扣款|退款/.test(message);
  return { code, message: safe ? message : fallback };
}

// Provider credits are not gateway quota. Keep the explicit receipt separate
// from the public error and never use it as a billing or refund instruction.
function upstreamSettlement(value) {
  if (typeof value.refunded !== "boolean") return null;
  const receipt = { refunded: value.refunded };
  if (value.refunded === true) {
    if (Number.isFinite(value.refunded_credits) && value.refunded_credits >= 0) receipt.refunded_credits = value.refunded_credits;
    if (typeof value.settlement_code === "string" && /^[A-Z][A-Z0-9_]{0,63}$/.test(value.settlement_code))
      receipt.settlement_code = value.settlement_code;
  }
  return receipt;
}

function taskError(value, httpStatus) {
  const error = value.error;
  const rejection = copyrightError(value);
  if (rejection && httpStatus !== 401 && httpStatus !== 403) return rejection.message;
  const detail = [value.code, error?.code, typeof error === "string" ? error : error?.message, value.message, value.status]
    .filter((item) => typeof item === "string").join(" ");
  if (httpStatus === 401 || /invalid_api_key|unauthorized|鉴权/i.test(detail)) return "歪比巴卜服务鉴权失败，请联系管理员。";
  if (httpStatus === 402 || /credit|balance|pricing|余额|积分|报价/i.test(detail)) return "歪比巴卜服务积分或报价异常，请联系管理员。";
  if (httpStatus === 429 || /rate_limit|请求过于频繁/i.test(detail)) return "歪比巴卜请求过于频繁，请稍后再试。";
  if (/cancelled|canceled|已取消/i.test(detail)) return "歪比巴卜任务已取消。";
  if (/asset|bad file|素材/i.test(detail)) return "歪比巴卜参考素材无效或已过期，请检查后重新上传。";
  return "歪比巴卜任务失败，请联系管理员。";
}

// Keep the signed URL byte-for-byte. Never expose the authenticated download_url.
function videoLink(data, apiKey) {
  const url = data.signed_download_url;
  const expires = data.signed_download_url_expires_at;
  if (typeof url !== "string" || !/^https:\/\/(?:[a-z0-9-]+\.)*xiaolongbao\.ltd\/video-artifacts\/[^\s?#\\]+\?[^\s#\\]+$/i.test(url)) return null;
  if (apiKey && url.includes(apiKey)) return null;
  if (!Number.isInteger(expires) || expires < Math.floor(Date.now() / 1000) + 60 || expires > 9999999999) return null;
  return { signed_download_url: url, signed_download_url_expires_at: expires };
}

function refreshVideoLink(ctx, taskId) {
  if (!taskId || !ctx.baseUrl || !ctx.apiKey) return null;
  try {
    const response = utils.fetch({
      method: "GET",
      url: ctx.baseUrl + "/v1/videos/" + encodeURIComponent(taskId) + "/download-url",
      headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json", "Cache-Control": "no-store" },
    });
    if (response.status === 200 && response.body?.id === taskId) return videoLink(response.body, ctx.apiKey);
  } catch (error) {
    // Signing is optional. Never log the response or retry a completed job.
  }
  return null;
}

export function pollHints(state, body) {
  // Also resume tasks persisted before 1.3.0 without submitting them again.
  const pauseStage = state?.pauseStage || (state?.review ? "requires_review" : "");
  const delaySeconds = Math.min(86400, Math.max(5, Math.ceil(Number(body?.poll_after_seconds) || 0)));
  return { pauseStage, delaySeconds };
}

export function parseTaskResult(ctx, body, response) {
  return parseResult(ctx, body, response, true);
}

function parseResult(ctx, body, response, canRefresh) {
  const value = plainObject(body) || {};
  const terminal = trimmed(value.status).toLowerCase();
  const terminalStatuses = {
    completed: "SUCCESS",
    succeeded: "SUCCESS",
    success: "SUCCESS",
    failed: "FAILURE",
    error: "FAILURE",
    cancelled: "FAILURE",
    canceled: "FAILURE",
  };
  const raw = terminalStatuses[terminal] ? terminal : trimmed(value.stage || value.status).toLowerCase();
  const statuses = {
    preparing_submission: "QUEUED",
    submitting: "QUEUED",
    confirming_submission: "QUEUED",
    requires_review: "QUEUED",
    queued: "QUEUED",
    pending: "QUEUED",
    submitted: "SUBMITTED",
    processing: "IN_PROGRESS",
    running: "IN_PROGRESS",
    in_progress: "IN_PROGRESS",
    generating: "IN_PROGRESS",
    preparing_download: "IN_PROGRESS",
    completed: "SUCCESS",
    succeeded: "SUCCESS",
    success: "SUCCESS",
    failed: "FAILURE",
    error: "FAILURE",
    cancelled: "FAILURE",
    canceled: "FAILURE",
  };
  const code = value.error?.code || value.code || value.error;
  const creditError = response?.status === 402 || code === "INSUFFICIENT_CREDITS" || code === "API_PRICING_UNAVAILABLE";
  // A failed lookup is not a failed generation. Keep polling the original ID
  // unless the service actually reported a terminal task state.
  const rejected = !raw && (copyrightError(value) || (!canRefresh && value.error));
  const status = terminalStatuses[terminal] || (creditError || rejected ? "FAILURE" : statuses[raw]);
  if (!status) return { status: "UNKNOWN", state: ctx.state || {}, reason: "歪比巴卜任务状态暂时无法识别，请稍后查询。" };
  const headers = response?.headers || {};
  const retry = trimmed(headers[Object.keys(headers).find((key) => key.toLowerCase() === "retry-after")]);
  const now = Date.now();
  const delay = /^\d+$/.test(retry) ? Number(retry) : (Date.parse(retry) - now) / 1000;
  const seconds = Math.max(pollHints(null, value).delaySeconds, delay || 0);
  const pauseStage = raw === "requires_review" && status === "QUEUED" ? raw : "";
  const state = { pauseStage, nextPollAt: now + Math.ceil(Math.min(86400, seconds) * 1000) };
  if (ctx.usageData || ctx.state?.usage) state.usage = ctx.usageData || ctx.state.usage;
  const taskData = {};
  if (pauseStage) taskData.stage = pauseStage;
  if (Array.isArray(value.images)) taskData.images = value.images.map((image, index) => ({ index: imageIndex(image, index) }));
  if (status === "SUCCESS" && actionKind(ctx.action) === "video" && (!value.object || value.object === "video")) {
    const id = value.id || value.task_id;
    if (!ctx.taskId || !id || id === ctx.taskId) {
      let link = videoLink(value, ctx.apiKey);
      if (!link && canRefresh && !(delay > 0) && (!response?.status || response.status === 200)) link = refreshVideoLink(ctx, ctx.taskId);
      if (link) Object.assign(taskData, link);
    }
  }
  const result = { status, state, taskData };
  if (value.progress !== undefined) {
    const progress = Number(String(value.progress).replace("%", ""));
    if (Number.isFinite(progress) && progress >= 0 && progress <= 100) result.progress = progress + "%";
  }
  if (status === "FAILURE") {
    const rejection = copyrightError(value);
    if (rejection) taskData.error = rejection;
    if (value.retryable === false || value.error?.retryable === false) taskData.retryable = false;
    const settlement = upstreamSettlement(value);
    if (settlement) taskData.upstream_settlement = settlement;
    result.reason = taskError(value, response?.status ?? response?.statusCode);
  }
  return result;
}

function imageIndex(image, fallback) {
  const index = Number(image && image.index);
  return Number.isInteger(index) && index >= 0 ? index : fallback;
}

function imageForArtifact(data, artifactKey) {
  if (!artifactKey || artifactKey.indexOf("image-") !== 0 || !Array.isArray(data.images)) return null;
  const wanted = Number(artifactKey.slice(6));
  if (!Number.isInteger(wanted) || wanted < 0) return null;
  for (let index = 0; index < data.images.length; index += 1) {
    if (imageIndex(data.images[index], index) === wanted) return data.images[index];
  }
  return null;
}

export function listArtifacts(task) {
  if (task.status !== "SUCCESS") return [];
  const data = plainObject(task.data) || {};
  if (Array.isArray(data.images) && data.images.length) return data.images.map((image, index) => ({ key: "image-" + imageIndex(image, index), type: "image" }));
  if (actionKind(task.action) === "video" || data.object === "video" || trimmed(data.download_url)) return [{ key: "video", type: "video" }];
  return [];
}

export function buildContentRequest(ctx) {
  const data = plainObject(ctx.data) || {};
  if (ctx.artifactKey === "video" && (actionKind(ctx.action) === "video" || data.object === "video" || trimmed(data.download_url))) {
    if (ctx.clientRequest.allowRedirect === true && ctx.status === "SUCCESS") {
      let link = videoLink(data, ctx.apiKey);
      if (!link || !/^https:\/\/xiaolongbao\.ltd\//i.test(link.signed_download_url)) link = refreshVideoLink(ctx, ctx.upstreamTaskId);
      if (link && /^https:\/\/xiaolongbao\.ltd\//i.test(link.signed_download_url)) {
        return { url: link.signed_download_url, method: ctx.clientRequest.method, credentialless: true, redirect: true };
      }
    }
    return {
      url: ctx.baseUrl + "/v1/videos/" + encodeURIComponent(ctx.upstreamTaskId) + "/content",
      method: ctx.clientRequest.method,
      headers: { Authorization: "Bearer " + ctx.apiKey },
    };
  }
  if (ctx.artifactKey && ctx.artifactKey.indexOf("image-") === 0) {
    const image = imageForArtifact(data, ctx.artifactKey);
    const index = Number(ctx.artifactKey.slice(6));
    if (image) {
      return {
        url: ctx.baseUrl + "/v1/images/" + encodeURIComponent(ctx.upstreamTaskId) + "/content/" + index,
        method: ctx.clientRequest.method,
        headers: { Authorization: "Bearer " + ctx.apiKey },
      };
    }
  }
  throw new Error("artifact_not_found");
}

export const protocols = {
  openai_image: {
    decodeRequest: function (ctx) {
      return decodeGeneration(ctx, "image");
    },
    render: function (ctx, task) {
      const data = plainObject(task.data) || {};
      const images = Array.isArray(data.images) ? data.images : [];
      const artifacts = plainObject(ctx.artifacts) || {};
      return {
        created: task.created_at,
        data: images
          .map(function (image, index) {
            const artifact = plainObject(artifacts["image-" + imageIndex(image, index)]);
            return { url: trimmed(artifact && artifact.url) };
          })
          .filter(function (image) {
            return image.url;
          }),
      };
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      return decodeGeneration(ctx, "video");
    },
    render: function (ctx, task) {
      const data = plainObject(task.data) || {};
      const artifacts = plainObject(ctx.artifacts) || {};
      const statusMap = { NOT_START: "queued", QUEUED: "queued", SUBMITTED: "queued", IN_PROGRESS: "in_progress", SUCCESS: "completed", FAILURE: "failed" };
      const output = {
        id: task.task_id,
        object: "video",
        model: task.properties ? task.properties.origin_model_name || "" : "",
        status: statusMap[task.status] || "unknown",
        progress: Number(String(task.progress || "0").replace("%", "")),
        created_at: task.created_at,
      };
      if (data.stage === "requires_review" && output.status === "queued") output.stage = data.stage;
      if (task.updated_at && (task.status === "SUCCESS" || task.status === "FAILURE")) output.completed_at = task.updated_at;
      if (task.status === "SUCCESS") {
        // Terminal reads render a saved snapshot and cannot make authenticated requests.
        const link = videoLink(data);
        if (link) Object.assign(output, link);
        const url = link ? link.signed_download_url : trimmed(artifacts.video?.url);
        if (url) output.url = url;
      }
      if (task.status === "FAILURE") {
        output.error = copyrightError(data) || { message: taskError({ message: task.fail_reason }), code: "task_failed" };
        if (data.retryable === false) output.error.retryable = false;
      }
      return output;
    },
  },
};
