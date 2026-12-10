"use strict";

let code = "";
let demo = false;
let running = false;
let saving = false;
let lostFocus = false;
let pendingResult;
let trial = 1;
let trialCount = 1;
const latencyTrials = 9;
const maxTransfers = 20;
const transferTime = 2_800;
const uploadBytes = 2 * 1024 * 1024;

function showPairError(message) {
  $("pair-status").textContent = message;
}

async function connect(input) {
  const normalized = input.trim().toUpperCase();
  if (!/^[A-Z2-9]+$/.test(normalized) || normalized.length !== (demo ? 4 : 10)) {
    showPairError("PCに表示された接続コードを確認してください。");
    return;
  }
  $("connect-button").disabled = true;
  showPairError("接続を確認中…");
  try {
    if (demo) {
      if (normalized !== "DEMO") throw Object.assign(new Error("Invalid pairing code"), { status: 401 });
    } else {
      await request("/api/device/session", { headers: { "X-WiFi-Code": normalized } });
    }
    code = normalized;
    try { sessionStorage.setItem("wifi-tuner-code", code); } catch {}
    $("pair-card").hidden = true;
    $("measurement-card").hidden = false;
    showPairError("");
  } catch (error) {
    showPairError(error.status === 401
      ? "接続コードが一致しません。PCに表示された最新のコードを入力してください。"
      : "PCに接続できません。同じ自宅ネットワークに接続し、アプリが起動しているか確認してください。");
  } finally {
    $("connect-button").disabled = false;
  }
}

function setProgress(text, value) {
  $("progress-status").textContent = trialCount === 1 ? text : `${trial}/${trialCount}回目 · ${text}`;
  $("progress-bar").value = ((trial - 1) * 100 + value) / trialCount;
}

function deviceRequest(path, options = {}) {
  return request("/api/device/" + path, { ...options, headers: { "X-WiFi-Code": code, ...options.headers } });
}

async function sampleLatency() {
  const samples = [];
  for (let i = 0; i < latencyTrials; i++) {
    checkVisibility();
    setProgress(`応答時間を測定中（${i + 1}/${latencyTrials}）`, 7 + i * 2);
    const start = performance.now();
    try {
      await deviceRequest("latency", { timeout: 1_200 });
      samples.push(performance.now() - start);
    } catch (error) {
      if (error.status === 401) throw error;
    }
    await sleep(45);
  }
  if (!samples.length) throw new Error("応答時間を測定できませんでした。接続を確認して再試行してください。");
  samples.sort((a, b) => a - b);
  const middle = Math.floor(samples.length / 2);
  const median = samples.length % 2 ? samples[middle] : (samples[middle - 1] + samples[middle]) / 2;
  return { latency: median, latencyP95: samples[Math.ceil(samples.length * .95) - 1], replies: samples.length };
}

function checkVisibility() {
  if (lostFocus || document.hidden) throw new Error("測定中に画面が切り替わりました。この画面を表示したまま測り直してください。");
}

async function measureRate(direction, body) {
  let transferred = 0;
  const start = performance.now();
  for (let i = 0; i < maxTransfers; i++) {
    checkVisibility();
    if (direction === "download") {
      const chunk = await deviceRequest("download", { timeout: 15_000 });
      if (chunk?.byteLength !== 4 * 1024 * 1024) throw new Error("下りの測定データを受信できませんでした。");
      transferred += chunk.byteLength;
    } else {
      await deviceRequest("upload", { method: "POST", body, timeout: 15_000 });
      transferred += body.byteLength;
    }
    if (performance.now() - start >= transferTime) break;
  }
  checkVisibility();
  return (transferred * 8) / (Math.max(1, performance.now() - start) * 1_000);
}

function randomUpload() {
  const data = new Uint8Array(uploadBytes);
  const piece = crypto.getRandomValues(new Uint8Array(64 * 1024));
  for (let offset = 0; offset < data.length; offset += piece.length) data.set(piece, offset);
  return data;
}

async function collectResult() {
  if (demo) {
    setProgress("応答時間を測定中…", 18);
    await sleep(350);
    setProgress("下り・上りを測定中…", 70);
    await sleep(600);
    return { down: 422.8, up: 267.4, latency: 4.2, latencyP95: 7.8, replies: 9 };
  }
  const result = await sampleLatency();
  setProgress("下り速度を測定中…", 35);
  result.down = await measureRate("download");
  setProgress("上り速度を測定中…", 66);
  result.up = await measureRate("upload", randomUpload());
  return result;
}

function showResult(result) {
  $("result-card").hidden = false;
  const content = $("device-result");
  content.replaceChildren();
  for (const [label, value, unit] of [["下り", result.down, "Mbps"], ["上り", result.up, "Mbps"], ["応答時間", result.latency, "ms"]]) {
    const entry = document.createElement("div");
    const measurement = element("dd", decimal.format(value));
    measurement.append(element("small", unit));
    entry.append(element("dt", label), measurement);
    content.append(entry);
  }
  $("device-result-detail").textContent = `応答時間：中央値 · 95%値 ${decimal.format(result.latencyP95)} ms · ${result.replies}/${latencyTrials} 応答`;
  $("save-status").textContent = demo ? "サンプル結果" : "結果をPCに送信中…";
}

function setFormDisabled(disabled) {
  for (const control of $("measure-form").elements) control.disabled = disabled;
}

async function save(result) {
  saving = true;
  $("start-button").disabled = true;
  $("retry-save").disabled = true;
  try {
    await deviceRequest("result", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(result) });
    pendingResult = undefined;
    $("save-status").textContent = "PCの測定履歴に保存しました。";
    $("measurement-error").hidden = true;
    $("retry-save").hidden = true;
    return true;
  } catch (error) {
    $("save-status").textContent = "PCへの保存を確認できません。";
    $("measurement-error").textContent = error.status === 401
      ? "PCで接続コードが変わりました。再接続して測り直してください。"
      : "PCが起動しているか確認し、保存を再試行してください。";
    $("measurement-error").hidden = false;
    $("retry-save").hidden = false;
    return false;
  } finally {
    saving = false;
    $("start-button").disabled = running;
    $("retry-save").disabled = false;
  }
}

function refreshRouterSettings(band, channel = "", width = "") {
  const options = wifiOptions[band];
  $("router-settings").hidden = !options;
  for (const [id, values, previous, unit] of [
    ["test-channel", options?.channels, channel, " ch"],
    ["test-width", options?.widths, width, " MHz"],
  ]) {
    const select = $(id);
    select.replaceChildren(new Option("未記録", ""));
    for (const value of values || []) select.add(new Option(settingLabel(value, unit), value));
    if (values?.includes(previous)) select.value = previous;
  }
  updateRepeatOption();
}

function updateRepeatOption() {
  $("repeat-label").hidden = !$("test-channel").value || !$("test-width").value;
}

function restoreConditions() {
  const fields = $("measure-form").elements;
  try {
    const saved = JSON.parse(sessionStorage.getItem("wifi-tuner-conditions"));
    if (saved) {
      for (const name of ["device", "place", "band", "stage"]) {
        fields.namedItem(name).value = saved[name];
      }
      refreshRouterSettings(fields.namedItem("band").value, saved.channel, saved.width);
    }
  } catch {}
}

async function runMeasurement(event) {
  event.preventDefault();
  if (running || saving) return;
  const values = Object.fromEntries(new FormData(event.target));
  values.place = values.place.trim();
  values.note = values.note.trim();
  if (!values.place) {
    $("measurement-error").textContent = "測定場所を入力してください。";
    $("measurement-error").hidden = false;
    return;
  }
  const { device, place, band, channel, width, stage } = values;
  try { sessionStorage.setItem("wifi-tuner-conditions", JSON.stringify({ device, place, band, channel, width, stage })); } catch {}
  trialCount = channel && width && $("repeat-measurements").checked ? 3 : 1;
  running = true;
  lostFocus = false;
  pendingResult = undefined;
  setFormDisabled(true);
  $("measurement-error").hidden = true;
  $("retry-save").hidden = true;
  $("result-card").hidden = true;
  $("measurement-progress").hidden = false;
  let completed = 0;
  try {
    for (trial = 1; trial <= trialCount; trial++) {
      checkVisibility();
      setProgress("測定を準備中…", 0);
      const metrics = await collectResult();
      const last = trial === trialCount;
      if (last) showResult(metrics);
      if (!demo) {
        const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (value) => value.toString(16).padStart(2, "0")).join("");
        pendingResult = { id, ...values, ...metrics };
        if (!(await save(pendingResult))) {
          if (!last) {
            showResult(metrics);
            $("save-status").textContent = "PCへの保存を確認できません。";
          }
          if (completed) $("measurement-error").textContent += ` ${completed}回分は保存済みです。`;
          break;
        }
      }
      completed++;
      if (last && trialCount > 1 && !demo) {
        $("save-status").textContent = `${trialCount}回分をPCの測定履歴に保存しました。表示は最後の測定です。`;
      }
      setProgress("測定が終わりました。", 100);
      if (!last) await sleep(900);
    }
  } catch (error) {
    $("measurement-error").textContent = error.status === 401
      ? "PCで接続コードが変わりました。再接続してください。"
      : error.status === 429
        ? "別の端末が測定中です。少し待ってから再試行してください。"
        : error instanceof TypeError || error.name === "AbortError" || error.status
          ? "PCとの通信に失敗しました。Wi-Fi接続を確認して再試行してください。"
          : error.message;
    if (completed && !demo) $("measurement-error").textContent += ` ${completed}回分は保存済みです。`;
    $("measurement-error").hidden = false;
  } finally {
    setFormDisabled(false);
    $("measurement-progress").hidden = true;
    running = false;
  }
}

async function runADBMeasurement(id) {
  const endpoint = "adb/" + id;
  const progressBox = $("measurement-progress");
  running = true;
  lostFocus = false;
  trialCount = 3;
  setFormDisabled(true);
  $("measure-form").hidden = true;
  progressBox.hidden = false;
  let accepted = false;
  const postResults = (rows) => deviceRequest(endpoint, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(rows),
  });
  try {
    const settings = await deviceRequest(endpoint);
    $("form-title").textContent = `USBから開始した測定 · ${settings.place}`;
    const rows = [];
    for (trial = 1; trial <= trialCount; trial++) {
      checkVisibility();
      setProgress("測定を準備中…", 0);
      rows.push(await collectResult());
      setProgress("測定が終わりました。", 100);
      if (trial < trialCount) await sleep(900);
    }
    await postResults(rows);
    accepted = true;
    showResult(rows.at(-1));
    $("save-status").textContent = "3回分をPCに送りました。Wi-Fiの接続確認と保存状況はPCで確認できます。";
  } catch {
    $("measurement-error").hidden = false;
    $("measurement-error").textContent = "USBから開始した測定を続けられませんでした。PCの端末測定で状況を確認してください。";
  } finally {
    if (!accepted) {
      try { await postResults([]); } catch {}
    }
    progressBox.hidden = true;
    running = false;
  }
}

async function initialize() {
  try {
    const mode = await request("/api/device-mode");
    demo = mode.demo;
    $("device-demo").hidden = !demo;
    $("back-to-demo").hidden = !demo;
    const adbID = new URLSearchParams(location.search).get("adb");
    let input = location.hash.slice(1);
    if (input || adbID) {
      history.replaceState(null, "", location.pathname);
    }
    if (!input) {
      try { input = sessionStorage.getItem("wifi-tuner-code"); } catch {}
    }
    if (input) {
      $("code").value = input;
      await connect(input);
      if (!demo && code && /^[0-9a-f]{32}$/.test(adbID ?? "")) await runADBMeasurement(adbID);
    }
  } catch {
    showPairError("PCに接続できません。測定ページのアドレスを確認してください。");
  }
}

$("pair-form").addEventListener("submit", (event) => {
  event.preventDefault();
  connect($("code").value);
});
$("measure-form").addEventListener("submit", runMeasurement);
$("measure-form").elements.namedItem("band").addEventListener("change", (event) => refreshRouterSettings(event.target.value));
$("test-channel").addEventListener("change", updateRepeatOption);
$("test-width").addEventListener("change", updateRepeatOption);
$("retry-save").addEventListener("click", () => {
  if (pendingResult && !running && !saving) save(pendingResult);
});
document.addEventListener("visibilitychange", () => {
  if (running && document.hidden) lostFocus = true;
});
restoreConditions();
initialize();
