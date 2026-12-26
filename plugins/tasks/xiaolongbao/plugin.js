const MAX_SECONDS = 3600;

export const meta = {
  apiVersion: 1,
  key: "xiaolongbao",
  name: "Xiaolongbao",
  icon: "image",
  description: {
    en: "Xiaolongbao asynchronous image and video generation",
    zh: "小笼包异步图片与视频生成",
  },
  version: "1.3.0",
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
    if (body[key] !== undefined && body[key] !== null && body[key] !== "") throw new Error(key + " is not supported by Xiaolongbao " + kind + " API");
  }
}

function normalizeVideoBody(body, model, files) {
  rejectUnsupported(body, ["image", "images", "input_reference", "file", "files", "negative_prompt", "audio", "seed", "metadata"], "video");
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
  rejectUnsupported(body, ["image", "images", "input_reference", "file", "files", "negative_prompt", "audio", "seed", "metadata"], "image");
  if (body.n !== undefined && numberValue(body.n, "n", 1, 128) !== 1) throw new Error("n must be 1; Xiaolongbao does not support image batches");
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

function catalogAddress(ctx) {
  return ctx.baseUrl.split(/[?#]/)[0].replace(/\/\/[^/]*@/, "//") + "/v1/models";
}

function catalogAuthError(ctx, response) {
  const headers = response.headers || {};
  const key = Object.keys(headers).find((name) => name.toLowerCase() === "x-request-id");
  const requestId = key && trimmed(headers[key]);
  let message = "Xiaolongbao " + catalogAddress(ctx) + ": HTTP 401; check the service address and Bearer API key";
  if (requestId && /^[\w.:-]{1,128}$/.test(requestId)) message += "; x-request-id: " + requestId;
  // Never echo the upstream error message or the request headers.
  let body = response.body;
  if (typeof body === "string") {
    try {
      body = JSON.parse(body);
    } catch {
      return message;
    }
  }
  const code = body && (body.code || (body.error && body.error.code));
  return code === "INVALID_API_KEY" ? message + "; INVALID_API_KEY" : message;
}

function modelCatalog(response, kind) {
  if (response.status < 200 || response.status >= 300) {
    throw new Error("Xiaolongbao model list request failed with HTTP " + response.status);
  }
  const page = typeof response.body === "string" ? JSON.parse(response.body) : response.body;
  if (!page || !Array.isArray(page.data) || page.error) throw new Error("Invalid Xiaolongbao model list");
  const models = [];
  const seen = new Set();
  for (const item of page.data) {
    // Some deployments return video entries even for ?type=image. Older lists omit type.
    if (item && item.type != null && item.type !== kind) continue;
    if (!item || typeof item.id !== "string" || !item.id.trim()) throw new Error("Missing Xiaolongbao model ID");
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
  if (response.status === 401) return { error: { status: 401, message: catalogAuthError(ctx, response) } };
  const models = new Map((ctx.state?.data || []).map((item) => [item.id, item]));
  for (const { id, group } of modelCatalog(response, ctx.state ? "video" : "image")) {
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

function resolveModelID(ctx, kind, mode) {
  const model = trimmed(ctx.upstreamModel) || trimmed(ctx.model);
  if (!model) throw new Error("model is required");
  if (modelUUID.test(model)) return model;

  const response = utils.fetch({
    url: ctx.baseUrl + "/v1/models?type=" + kind,
    headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json" },
  });
  if (response.status === 401) throw new Error(catalogAuthError(ctx, response));
  const catalog = modelCatalog(response, kind);
  if (!catalog.length) throw new Error("No usable Xiaolongbao " + kind + " models at " + catalogAddress(ctx) + "?type=" + kind);
  let chosen = catalog.find((item) => item.id === model);
  if (!chosen) {
    const id = modelAliases(catalog).get(model);
    if (id === null) throw new Error("Ambiguous Xiaolongbao model name; use the model ID");
    if (!id) throw new Error("Unknown Xiaolongbao " + kind + " model");
    chosen = catalog.find((item) => item.id === id);
  }
  if (Array.isArray(chosen.modes) && !chosen.modes.some((entry) => (typeof entry === "string" ? entry : entry && entry.id) === mode)) {
    throw new Error("Unsupported Xiaolongbao " + kind + " mode: " + mode);
  }
  return chosen.id;
}

function lookup(ctx, path) {
  const response = utils.fetch({ url: ctx.baseUrl + path, headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json" } });
  if (response.status === 401) throw new Error(catalogAuthError(ctx, response));
  if (response.status !== 200) throw new Error("Xiaolongbao lookup failed with HTTP " + response.status);
  const value = typeof response.body === "string" ? JSON.parse(response.body) : response.body;
  if (!plainObject(value) || value.error) throw new Error("Invalid Xiaolongbao response");
  return plainObject(value.data) || value;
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
    return { path, fields: "id type name group modes capabilities assets sizes resolutions aspect_ratios max_reference_images default_resolution quote prices credit_price resolution_prices".split(" ") };
  }
  if (operation !== "quote") throw new Error("Invalid operation");
  const params = keys.sort().map((name) => {
    const values = query[name];
    if (!["mode", "resolution", "seconds", "reference_seconds"].includes(name) || values.length !== 1 || !values[0] || values[0].length > 128) throw new Error("Invalid quote query");
    return name + "=" + encodeURIComponent(values[0]);
  });
  return {
    path: path + "/quote" + (params.length ? "?" + params.join("&") : ""),
    fields: "model id name calculation type mode resolution seconds reference_seconds credits_per_request min_credits max_credits bills_reference_seconds charged note".split(" "),
  };
}

export function parseAssetUpload({ status, body }) {
  if (status !== 201 || !plainObject(body) || body.error != null || typeof body.id !== "string") throw new Error("Invalid asset receipt");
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

function validateAssets(body, files, kind, detail, spec) {
  const frameMode = body.mode === "first_frame" || body.mode === "first_last_frame";
  const counts = { image: 0, video: 0, audio: 0 };
  const total = files.length || body.asset_ids?.length || 0;
  if ((body.mode === "text") !== (total === 0) || body.mode === "frames") throw new Error("asset_ids or files must match mode");
  checkCount(total, 0, 50);
  if (kind === "image" && detail.max_reference_images != null && total > detail.max_reference_images) throw new Error("Too many reference images");
  const caps = spec.capabilities || {};
  const limits = assetRules(spec.assets || caps.assets) || {};
  const imageRule = limits.image ?? limits.images;
  const optionalLast = (imageRule?.min_count ?? imageRule?.min ?? caps.min_reference_images) === 1;
  if (body.mode === "first_frame" && total !== 1) throw new Error("First frame requires one image");
  if (body.mode === "first_last_frame" && total !== 2 && !(optionalLast && total === 1)) throw new Error("First and last frames require two images");
  const items = files.map((file) => {
    const mime = file.mimeType;
    if (!/^(image\/(png|jpeg|webp|gif)|video\/(mp4|quicktime|webm)|audio\/(mpeg|wav|mp4|aac|ogg|flac|webm))$/.test(mime)) throw new Error("Unsupported reference format");
    const type = mime.split("/")[0];
    if (type !== "image" && (kind === "image" || frameMode)) throw new Error("Image assets required");
    if (!(file.size > 0 && file.size <= (type === "image" ? 25 : 30) * 1048576)) throw new Error("Invalid reference file size");
    counts[type]++;
    return { fileRef: file.ref, path: "/v1/assets?type=" + encodeURIComponent(mime) };
  });
  if (body.reference_seconds && (!total || frameMode || (files.length && !counts.video) || body.reference_seconds > (limits.video?.max_seconds ?? limits.videos?.max_seconds ?? caps.max_reference_seconds))) throw new Error("Invalid reference_seconds");
  // An existing ID carries no media metadata. Its bytes are checked by the account-bound upstream.
  if (!files.length && (kind === "image" || frameMode)) counts.image = total;
  for (const layer of [detail, detail.capabilities, spec, caps]) {
    if (!layer) continue;
    checkCount(total, layer.min_assets, layer.max_assets);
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
      if (layer["supports_" + type] === false || (layer.asset_types && !layer.asset_types.includes(type)) ||
          (typed && rule == null) || rule === false || rule?.enabled === false) throw new Error("Unsupported asset type");
      for (let i = 0; i < files.length; i++) {
        const mime = files[i].mimeType;
        if (!mime.startsWith(type + "/")) continue;
        const extension = { "image/jpeg": "jpg", "video/quicktime": "mov", "audio/mpeg": "mp3", "audio/mp4": "m4a" }[mime];
        for (const formats of [rule?.formats, rule?.mime_types, layer[type + "_formats"]]) {
          if (formats != null && (!Array.isArray(formats) || !formats.some((item) => {
            const name = trimmed(item).toLowerCase().replace(/^\./, "");
            return name === mime || name === mime.split("/")[1] || name === extension;
          }))) throw new Error("Unsupported model asset format");
        }
        if (files[i].size > rule?.max_size_mb * 1048576) throw new Error("Asset too large");
        if (type === "image") continue;
        const item = items[i];
        if (rule?.min_duration_seconds != null) item.minDurationSeconds = Math.max(item.minDurationSeconds ?? 0, rule.min_duration_seconds);
        if (rule?.max_duration_seconds != null) item.maxDurationSeconds = Math.min(item.maxDurationSeconds ?? Infinity, rule.max_duration_seconds);
      }
    }
  }
  return items.length ? { idField: "asset_ids", items } : undefined;
}

export function buildSubmitRequest(ctx) {
  const kind = actionKind(ctx.action);
  const body = plainObject(ctx.requestBody) || {};
  const files = ctx.files || [];
  if (body.asset_count !== undefined && body.asset_count !== files.length) throw new Error("asset files changed after decoding");
  const normalized = kind === "image" ? normalizeImageBody(body, ctx.model, files) : normalizeVideoBody(body, ctx.model, files);
  const model = resolveModelID(ctx, kind, normalized.mode);
  if (model === "." || model === ".." || /[\\/?#%]/.test(model)) throw new Error("Invalid model ID");
  normalized.model = model;
  const path = "/v1/models/" + encodeURIComponent(model);
  const detail = lookup(ctx, path);
  if (detail.id !== model || detail.type !== kind || !Array.isArray(detail.modes)) throw new Error("Invalid Xiaolongbao model type or ID");
  const mode = detail.modes.find((item) => (typeof item === "string" ? item : item?.id) === normalized.mode);
  if (!mode) throw new Error("Unsupported Xiaolongbao " + kind + " mode");
  const spec = plainObject(mode) || {};
  const uploads = validateAssets(normalized, files, kind, detail, spec);
  for (const key of ["resolution", "aspect_ratio", "size"]) {
    const options = spec[key + "s"] || spec.capabilities?.[key + "s"] || detail[key + "s"];
    if (normalized[key] !== undefined && typeof normalized[key] !== "string") throw new Error("Unsupported " + key);
    if (!normalized[key] && kind === "video" && key !== "size" && Array.isArray(options)) {
      const preferred = key === "aspect_ratio" ? "16:9" : spec.default_resolution || detail.default_resolution;
      normalized[key] = options.includes(preferred) ? preferred : options[0];
    }
    if ((normalized[key] || (kind === "video" && key !== "size")) && (!Array.isArray(options) || !options.includes(normalized[key]))) throw new Error("Unsupported " + key);
  }
  if (kind === "video") {
    const durations = (spec.durations || spec.capabilities?.durations)?.[normalized.resolution];
    if (!Array.isArray(durations) || !durations.length) throw new Error("No video durations available");
    normalized.seconds = numberValue(normalized.seconds ?? durations[0], "seconds", 1, MAX_SECONDS);
    if (!durations.includes(normalized.seconds)) throw new Error("Unsupported seconds");
  }
  const query = ["mode", "resolution", "seconds", "reference_seconds"].filter((key) => normalized[key] !== undefined)
    .map((key) => key + "=" + encodeURIComponent(normalized[key])).join("&");
  const quote = lookup(ctx, path + "/quote?" + query);
  const credits = quote.credits_per_request;
  if (!Number.isFinite(credits) || credits <= 0 || quote.charged === true) throw new Error("No valid Xiaolongbao price");
  const balance = lookup(ctx, "/v1/balance");
  if (!Number.isFinite(balance.available_credits) || balance.available_credits < credits) throw new Error("Insufficient upstream credits");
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
  if (!taskId) throw new Error(body.error ? taskError(ctx, body) : "task_id is empty");
  const parsed = parseTaskResult(ctx, body.status || body.stage || body.error ? body : { ...body, status: "submitted" }, resp);
  const taskData = ctx.files?.length && !body.status && !body.stage && !body.error ? { id: taskId } : { status: parsed.status, stage: parsed.state.pauseStage || undefined };
  const result = { taskId, taskData, state: parsed.state };
  if (parsed.status === "FAILURE") {
    result.immediate = { status: "FAILURE", reason: parsed.reason, progress: "100%" };
  } else if (parsed.status === "SUCCESS" && actionKind(ctx.action) === "video") {
    const facts = extractUsageOnComplete({ state: parsed.state, action: ctx.action }, parsed, body);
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
    if (!item || (!Number.isInteger(item.index) || item.index < 0) && !trimmed(item.download_url || item.url || item.b64_json)) return undefined;
    count += 1;
  }
  return count;
}

export function extractUsage(ctx) {
  const request = ctx.usageData || ctx.requestBody || {};
  const facts = {};
  if (actionKind(ctx.action) === "image") facts.image_count = 1;
  else if (request.seconds !== undefined || request.duration !== undefined) facts.seconds = numberValue(request.seconds ?? request.duration, "seconds", 1, MAX_SECONDS);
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
  if (task.state?.usage?.billsReference && Number.isInteger(value.reference_seconds) && value.reference_seconds >= 1 && value.reference_seconds <= MAX_SECONDS) facts.reference_seconds = value.reference_seconds;
  return facts;
}

export function buildQueryRequest(ctx) {
  const kind = actionKind(ctx.action);
  return {
    url: ctx.baseUrl + "/v1/tasks/" + encodeURIComponent(ctx.taskId),
    fallbackURL: ctx.baseUrl + (kind === "image" ? "/v1/images/" : "/v1/videos/") + encodeURIComponent(ctx.taskId),
    method: "GET",
    headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json" },
  };
}

function taskError(ctx, value) {
  const error = value.error;
  const message = trimmed(typeof error === "string" ? error : error?.message || error?.code || value.message || value.code);
  if (/credits|balance|余额|积分/i.test(message)) return "Upstream credit or pricing error";
  return message && !(ctx.apiKey && message.includes(ctx.apiKey)) ? message.slice(0, 512) : "task failed";
}

export function pollHints(state, body) {
  // Also resume tasks persisted before 1.3.0 without submitting them again.
  const pauseStage = state?.pauseStage || (state?.review ? "requires_review" : "");
  const delaySeconds = Math.min(86400, Math.max(5, Math.ceil(Number(body?.poll_after_seconds) || 0)));
  return { pauseStage, delaySeconds };
}

export function parseTaskResult(ctx, body, response) {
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
  const status = terminalStatuses[terminal] || (creditError || (!raw && value.error) ? "FAILURE" : statuses[raw]);
  if (!status) return { status: "UNKNOWN", state: ctx.state || {}, reason: "unrecognized status: " + trimmed(value.status) };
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
  const result = { status, state, taskData };
  if (value.progress !== undefined) {
    const progress = Number(String(value.progress).replace("%", ""));
    if (Number.isFinite(progress) && progress >= 0 && progress <= 100) result.progress = progress + "%";
  }
  if (status === "FAILURE") {
    result.reason = creditError ? "Upstream credit or pricing error" : taskError(ctx, value);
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
        const artifact = plainObject(artifacts.video);
        const url = trimmed(artifact && artifact.url);
        if (url) output.url = url;
      }
      if (task.status === "FAILURE") output.error = { message: task.fail_reason || "task failed", code: "task_failed" };
      return output;
    },
  },
};
