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
  version: "1.2.0",
  author: { name: "QuantumNous" },
  fetchMode: "per_task",
  upstreams: ["vendor"],
  baseUrl: "https://api.xiaolongbao.ltd/developer",
  usageSchema: {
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
  if (!prompt && !assets && !files) throw new Error("prompt is required");
  if (body.mode != null && typeof body.mode !== "string") throw new Error("mode must be a video mode ID");
  const result = copySupported(body, ["prompt", "mode", "resolution", "aspect_ratio"]);
  result.model = model;
  result.mode = trimmed(result.mode) || (assets || files ? "reference" : "text");
  if (body.seconds !== undefined) result.seconds = numberValue(body.seconds, "seconds", 1, MAX_SECONDS);
  else if (body.duration !== undefined) result.seconds = numberValue(body.duration, "duration", 1, MAX_SECONDS);
  if (assets) result.asset_ids = assets;
  return result;
}

function normalizeImageBody(body, model, files) {
  rejectUnsupported(body, ["image", "images", "input_reference", "file", "files", "negative_prompt", "audio", "seed", "metadata"], "image");
  if (body.n !== undefined && Number(body.n) !== 1) throw new Error("n must be 1; Xiaolongbao does not support image batches");
  const prompt = trimmed(body.prompt);
  if (!prompt) throw new Error("prompt is required");
  const assets = normalizeAssetIds(body.asset_ids);
  const result = copySupported(body, ["prompt", "mode", "size", "aspect_ratio", "resolution"]);
  result.model = model;
  result.mode = trimmed(result.mode) || (assets || files ? "reference" : "text");
  if (result.mode !== "text" && result.mode !== "reference") throw new Error("mode must be text or reference");
  if (assets) result.asset_ids = assets;
  if (result.mode === "reference" && !assets && !files) throw new Error("asset_ids are required for reference image generation");
  return result;
}

function multipartBody(ctx) {
  if (!ctx.body || ctx.body.kind !== "multipart") throw new Error("JSON or multipart body required");
  const fields = ctx.body.fields || {};
  const files = ctx.body.files || [];
  if (files.length) {
    if (files.length > 32 || files.some((file) => file.field !== "assets" || !file.size)) throw new Error("expected 1 to 32 non-empty assets");
    if (!fields.asset_count || fields.asset_count[0] !== String(files.length)) throw new Error("asset_count does not match files");
    const allowed = ["model", "prompt", "mode", "asset_count", "resolution", "aspect_ratio", "size", "seconds", "duration", "n"];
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
  const req = multipart ? multipartBody(ctx) : parseJsonObjectBody(ctx);
  const files = multipart && ctx.body.files && ctx.body.files.length;
  const model = trimmed(ctx.model);
  const body = kind === "image" ? normalizeImageBody(req, model, files) : normalizeVideoBody(req, model, files);
  if (files) {
    if (body.mode === "text" || body.mode === "frames") throw new Error("a reference or frame mode ID is required");
    // Keep only the count through decoding. The host owns the file handles.
    body.asset_count = files;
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

export function buildSubmitRequest(ctx) {
  const kind = actionKind(ctx.action);
  const body = plainObject(ctx.requestBody) || {};
  const files = (ctx.files || []).length;
  if (files !== (body.asset_count || 0) || (files && body.asset_ids !== undefined)) throw new Error("asset files changed after decoding");
  const normalized = kind === "image" ? normalizeImageBody(body, ctx.model, files) : normalizeVideoBody(body, ctx.model, files);
  const model = resolveModelID(ctx, kind, normalized.mode);
  normalized.model = model;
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
    action: ctx.action,
    rewriteModel: model,
  };
}

export function parseSubmitResponse(ctx, resp) {
  const body = plainObject(resp.body) || {};
  if (body.error && ctx.files?.length) throw new Error("generation with uploaded assets failed");
  if (body.error) throw new Error(typeof body.error === "string" ? body.error : body.error.message || "submit failed");
  const taskId = trimmed(body.id || body.task_id);
  if (!taskId) throw new Error("task_id is empty");
  // A submit response can echo private inputs. Polling only needs the job ID.
  return { taskId: taskId, taskData: ctx.files?.length ? { id: taskId } : body };
}

function countValidImages(images) {
  if (!Array.isArray(images) || images.length === 0 || images.length > 100) return undefined;
  let count = 0;
  for (const image of images) {
    const item = plainObject(image);
    if (!item || !trimmed(item.download_url || item.url || item.b64_json)) return undefined;
    count += 1;
  }
  return count;
}

export function extractUsage(ctx) {
  const request = plainObject(ctx.requestBody) || {};
  if (actionKind(ctx.action) === "image") return { image_count: 1 };
  const facts = {};
  const seconds = request.seconds === undefined ? request.duration : request.seconds;
  if (seconds !== undefined) facts.seconds = numberValue(seconds, "seconds", 1, MAX_SECONDS);
  return facts;
}

export function extractUsageOnComplete(task, taskResult, body) {
  const value = plainObject(body) || {};
  const facts = {};
  const imageCount = countValidImages(value.images);
  if (imageCount !== undefined) facts.image_count = imageCount;
  const seconds = value.seconds === undefined ? value.duration : value.seconds;
  if (seconds !== undefined) {
    const number = Number(seconds);
    if (Number.isInteger(number) && number >= 1 && number <= MAX_SECONDS) facts.seconds = number;
  }
  return facts;
}

export function buildQueryRequest(ctx) {
  const kind = actionKind(ctx.action);
  return {
    url: ctx.baseUrl + (kind === "image" ? "/v1/images/" : "/v1/videos/") + encodeURIComponent(ctx.taskId),
    method: "GET",
    headers: { Authorization: "Bearer " + ctx.apiKey, Accept: "application/json" },
  };
}

export function parseTaskResult(ctx, body) {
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
  const status = statuses[raw];
  if (!status) return { status: "UNKNOWN", reason: "unrecognized status: " + trimmed(value.status) };
  const result = { status: status };
  if (value.progress !== undefined) {
    const progress = Number(String(value.progress).replace("%", ""));
    if (Number.isFinite(progress) && progress >= 0 && progress <= 100) result.progress = progress + "%";
  }
  if (status === "FAILURE") {
    const error = plainObject(value.error);
    result.reason = trimmed(error && (error.message || error.code)) || trimmed(value.message) || "task failed";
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
  if (trimmed(data.download_url)) return [{ key: "video", type: "video" }];
  return [];
}

export function buildContentRequest(ctx) {
  const data = plainObject(ctx.data) || {};
  if (ctx.artifactKey === "video" && trimmed(data.download_url)) {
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
            return { url: trimmed((artifact && artifact.url) || (image && (image.download_url || image.url))) };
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
      if (task.updated_at) output.completed_at = task.updated_at;
      if (task.status === "SUCCESS") {
        const artifact = plainObject(artifacts.video);
        const url = trimmed((artifact && artifact.url) || data.download_url);
        if (url) output.url = url;
      }
      if (task.status === "FAILURE") output.error = { message: task.fail_reason || "task failed", code: "task_failed" };
      return output;
    },
  },
};
