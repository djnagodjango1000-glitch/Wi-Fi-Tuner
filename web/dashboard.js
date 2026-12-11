"use strict";

const pages = { overview: "概要", measure: "端末測定", recommend: "おすすめ設定", tune: "設定ガイド", history: "測定履歴" };
let rows = [];
let historyLoaded = false;
let lastDiagnosis;
let historyKey;
let refreshing = false;
let comparisonPinned = false;

function showPage() {
  const hash = location.hash.slice(1);
  const page = Object.hasOwn(pages, hash) ? hash : "overview";
  for (const [name, label] of Object.entries(pages)) {
    $(name).hidden = name !== page;
    const link = document.querySelector(`[data-view="${name}"]`);
    if (name === page) {
      link.setAttribute("aria-current", "page");
      $("page-label").textContent = label;
    } else {
      link.removeAttribute("aria-current");
    }
  }
  window.scrollTo(0, 0);
  if (page === "history" || page === "tune" || page === "recommend") refreshHistory();
}

function renderProfile(profile) {
  renderTuningAvailability(profile);
  const { network, demo, code, deviceURL, pairURL } = profile;
  $("demo-notice").hidden = !demo;
  if (demo && profile.downloadURL) {
    $("release-link").href = profile.downloadURL;
    $("release-link").hidden = false;
  }
  $("data-warning").hidden = !profile.historyError;
  $("adb-section").hidden = !deviceURL;
  if (demo) {
    $("adb-form").hidden = true;
    $("adb-status").textContent = "Windows版では、USB接続したPixel 6aの測定をPCから開始できます。";
  }
  $("sidebar-mode").textContent = demo ? "サンプル環境" : "ローカルで動作";
  $("workspace-mode").replaceChildren(element("i"), document.createTextNode(
    demo ? "プレビュー" : network.wired ? `有線LAN${network.link ? " · " + network.link : ""}` : network.ip ? "ネットワーク接続あり" : "LAN情報を取得できません"
  ));
  $("workspace-mode").classList.toggle("neutral", !network.wired);
  $("pc-adapter").textContent = network.adapter
    ? `${network.wired ? "有線LAN" : network.adapter}${network.link ? " · " + network.link : ""}`
    : "未検出";
  $("router-ip").textContent = network.gateway || "未検出";
  if (!demo && /^(\d{1,3}\.){3}\d{1,3}$/.test(network.gateway)) {
    $("gateway-link").href = "http://" + network.gateway + "/";
    $("gateway-link").hidden = false;
  }
  if (deviceURL) {
    $("pairing-info").hidden = false;
    $("pair-unavailable").hidden = true;
    $("pair-address").value = demo ? new URL(deviceURL, location.href).href : deviceURL;
    $("pair-code").textContent = code;
    if (demo) {
      $("demo-device").href = pairURL;
      $("demo-device").hidden = false;
    } else {
      $("pair-qr").src = "/api/qr";
      $("pair-qr").hidden = false;
    }
  } else {
    $("pair-unavailable").textContent = "端末測定用のIPアドレスが見つかりません。PCを自宅のルーターに有線でつなぎ、アプリを再起動してください。";
  }
}

async function diagnose({ sample = false } = {}) {
  const button = $("diagnose");
  if (button.disabled) return;
  button.disabled = true;
  $("diagnostic-time").textContent = "診断中…";
  try {
    if (!sample) await sleep(160);
    const result = await request("/api/diagnose", { method: "POST", headers: { "X-WiFi-Console": "1" }, timeout: 12_000 });
    lastDiagnosis = result;
    renderDiagnosis(result);
    renderFinding();
  } catch {
    $("diagnostic-time").textContent = "診断に失敗しました。再度お試しください。";
  } finally {
    button.disabled = false;
  }
}

function renderDiagnosis(result) {
  $("diagnostic-time").textContent = "診断時刻 " + moment.format(new Date(result.time));
  const gateway = $("gateway-value");
  const status = result.gateway;
  gateway.className = "metric-value";
  if (status.state === "ok") {
    gateway.replaceChildren(document.createTextNode(decimal.format(status.latency)), element("small", "ms"));
    $("gateway-detail").textContent = `Ping中央値 · ${status.replies}/5 応答`;
  } else {
    gateway.classList.add("warn");
    gateway.textContent = status.state === "unreachable" ? "応答なし" : "未取得";
    $("gateway-detail").textContent = status.state === "unreachable" ? "Pingで応答を確認できません" : "ゲートウェイを確認できません";
  }
  for (const [family, name] of [["ipv4", "IPv4"], ["ipv6", "IPv6"]]) {
    const value = $(family + "-value");
    const success = result[family].state === "ok";
    value.className = "metric-value " + (success ? "ok" : "warn");
    value.textContent = success ? "接続OK" : "未確認";
    $(family + "-detail").textContent = (success ? "HTTPS 到達 · " : "HTTPS 応答未確認 · ") + name;
  }
}

function renderFinding() {
  const latest = rows[0];
  if (lastDiagnosis && ["ipv4", "ipv6"].some((family) => lastDiagnosis[family].state !== "ok")) {
    $("finding-text").textContent = "PC診断で外部到達性を確認できない項目があります。ルーターのインターネット状態を確認し、Wi-Fiの結果とは分けて判断します。";
  } else if (!latest) {
    $("finding-text").textContent = "端末測定をすると、最新の結果に応じた確認項目が表示されます。";
  } else {
    let suggestion;
    if (latest.replies < 9 || latest.latencyP95 - latest.latency >= 12) {
      suggestion = "応答にばらつきが出ました。同じ場所で設定別に測り、「おすすめ設定」で比較できます。";
    } else if (latest.band === "不明") {
      suggestion = "接続帯域を確認して測り直すと、帯域別に比較できます。";
    } else {
      suggestion = "この測定では応答が大きく乱れていません。速度や安定性に気になる点がある場合は、同じ場所で複数回比較します。";
    }
    $("finding-text").textContent = `最新の測定（${latest.device}・${latest.place}）。${suggestion}`;
  }
}

function samePlace(a, b) {
  return measurementScope(a) === measurementScope(b);
}

function fillOptions(select, options, previous) {
  select.replaceChildren(new Option("記録を選択", ""));
  for (const row of options) {
    select.add(new Option(`${row.device} · ${row.place} · ${row.band} · ${moment.format(new Date(row.time))}`, row.id));
  }
  if (options.some((row) => row.id === previous)) select.value = previous;
}

async function refreshHistory() {
  if (refreshing) return;
  refreshing = true;
  try {
    const records = await request("/api/history");
    const key = records.map((row) => row.id).join(",");
    if (historyLoaded && historyKey === key) return;
    const before = $("before-record");
    const after = $("after-record");
    const beforeOptions = records.filter((row) => row.stage === "before");
    const afterOptions = records.filter((row) => row.stage === "after");
    const previousBefore = before.value;
    const previousAfter = after.value;
    rows = records;
    historyLoaded = true;
    historyKey = key;
    fillOptions(before, beforeOptions, previousBefore);
    fillOptions(after, afterOptions, previousAfter);
    if (!comparisonPinned) {
      const latestAfter = afterOptions.find((last) => beforeOptions.some((base) => samePlace(base, last) && Date.parse(base.time) <= Date.parse(last.time)));
      if (latestAfter) {
        before.value = beforeOptions.find((base) => samePlace(base, latestAfter) && Date.parse(base.time) <= Date.parse(latestAfter.time)).id;
        after.value = latestAfter.id;
      }
    }
    renderHistory();
    renderComparison();
    renderFinding();
    updateRecommendation(records);
  } catch {
    if (!historyLoaded) {
      const message = "履歴の取得に失敗しました。アプリが起動しているか確認してください。";
      $("comparison-message").textContent = message;
      $("recommend-result-detail").textContent = message;
    }
  } finally {
    refreshing = false;
  }
}

function renderHistory() {
  $("history-count").textContent = rows.length + " 件";
  const target = $("history-rows");
  target.replaceChildren();
  if (rows.length === 0) {
    const cell = element("td", "端末で測定するとここに表示されます。", "empty");
    cell.colSpan = 5;
    const row = document.createElement("tr");
    row.append(cell);
    target.append(row);
    return;
  }
  for (const row of rows) {
    const tr = document.createElement("tr");
    tr.append(
      historyCell(moment.format(new Date(row.time)), row.stage === "before" ? "変更前" : "変更後"),
      historyCell(row.device, row.place + " · " + recordedSettings(row)),
      historyCell(`${decimal.format(row.down)} / ${decimal.format(row.up)} Mbps`),
      historyCell(`${decimal.format(row.latency)} ms`, `95%値 ${decimal.format(row.latencyP95)} ms · ${row.replies}/9 応答`),
      historyCell(row.note || "—")
    );
    target.append(tr);
  }
}

function historyCell(label, detail) {
  const cell = document.createElement("td");
  cell.append(element("strong", label));
  if (detail) cell.append(element("small", detail));
  return cell;
}

function renderComparison() {
  const before = rows.find((row) => row.id === $("before-record").value);
  const after = rows.find((row) => row.id === $("after-record").value);
  const message = $("comparison-message");
  const charts = $("comparison");
  const notes = $("compare-settings");
  charts.hidden = true;
  notes.hidden = true;
  if (!before || !after) {
    message.textContent = rows.length > 0 ? "同じ端末・場所の変更前と変更後を選んでください。" : "測定履歴はまだありません。端末測定で変更前の記録を取ってください。";
    return;
  }
  if (!samePlace(before, after)) {
    message.textContent = "端末と場所が一致する記録を選ぶと比較できます。";
    return;
  }
  message.textContent = before.device + " · " + before.place;
  charts.replaceChildren(
    comparisonTile("下り", before.down, after.down, "Mbps"),
    comparisonTile("上り", before.up, after.up, "Mbps"),
    comparisonTile("応答時間", before.latency, after.latency, "ms")
  );
  charts.hidden = false;
  notes.textContent = `変更前：${recordedSettings(before)}（${before.note || "メモなし"}） ／ 変更後：${recordedSettings(after)}（${after.note || "メモなし"}）`;
  notes.hidden = false;
}

function recordedSettings(row) {
  return row.channel || row.width ? wifiLabel(row) : row.band;
}

function chooseComparison() {
  comparisonPinned = true;
  renderComparison();
}

function comparisonTile(title, before, after, unit) {
  const tile = element("div", undefined, "comparison-tile");
  const heading = element("h3", title);
  const difference = unit === "ms" ? after - before : (after / before - 1) * 100;
  const precision = unit === "ms" ? 1 : 0;
  const rounded = Number(difference.toFixed(precision));
  const color = rounded === 0 ? "" : (unit === "ms" ? rounded < 0 : rounded > 0) ? " good" : " bad";
  const label = (rounded > 0 ? "+" : "") + rounded.toFixed(precision) + (unit === "ms" ? " ms" : "%");
  heading.append(element("span", label, "delta" + color));
  tile.append(heading);
  const max = Math.max(before, after, .1);
  for (const [name, value] of [["変更前", before], ["変更後", after]]) {
    const track = element("div", undefined, "comparison-track" + (name === "変更後" ? " after" : ""));
    const meter = document.createElement("meter");
    meter.max = max;
    meter.value = value;
    meter.setAttribute("aria-hidden", "true");
    track.append(element("span", name), meter, element("span", decimal.format(value) + " " + unit));
    tile.append(track);
  }
  return tile;
}

async function copyAddress() {
  const input = $("pair-address");
  try {
    await navigator.clipboard.writeText(input.value);
    $("copy-status").textContent = "アドレスをコピーしました。";
  } catch {
    input.focus();
    input.select();
    $("copy-status").textContent = "選択したアドレスをコピーしてください。";
  }
}

function updateADBSettingOptions() {
  const options = wifiOptions[$("adb-band").value];
  for (const [id, values, unit] of [["adb-channel", options.channels, " ch"], ["adb-width", options.widths, " MHz"]]) {
    const select = $(id);
    select.replaceChildren(new Option("選択してください", ""));
    for (const value of values) select.add(new Option(settingLabel(value, unit), value));
  }
}

async function refreshADBStatus() {
  if (!$("adb-section").open || $("adb-section").hidden || $("adb-form").hidden) return;
  try {
    const status = await request("/api/adb");
    $("adb-status").textContent = status.message;
    $("adb-start").disabled = status.phase === "checking" || status.phase === "measuring";
  } catch {
    $("adb-status").textContent = "USB測定の状況を取得できません。";
    $("adb-start").disabled = false;
  }
}

$("adb-band").addEventListener("change", updateADBSettingOptions);
$("adb-section").addEventListener("toggle", refreshADBStatus);
$("adb-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const fields = Object.fromEntries(new FormData(event.target));
  $("adb-start").disabled = true;
  try {
    await request("/api/adb", { method: "POST", headers: { "X-WiFi-Console": "1", "Content-Type": "application/json" }, body: JSON.stringify(fields) });
    await refreshADBStatus();
  } catch (error) {
    if (error.status === 409) {
      await refreshADBStatus();
      return;
    }
    $("adb-status").textContent = "USB測定を開始できません。入力内容とPCの接続を確認してください。";
    $("adb-start").disabled = false;
  }
});
updateADBSettingOptions();

window.addEventListener("hashchange", showPage);
$("diagnose").addEventListener("click", () => diagnose());
$("copy-address").addEventListener("click", copyAddress);
$("before-record").addEventListener("change", chooseComparison);
$("after-record").addEventListener("change", chooseComparison);
showPage();
refreshHistory();
setInterval(() => { if (!document.hidden) refreshHistory(); }, 4_000);
setInterval(() => { if (!document.hidden) refreshADBStatus(); }, 2_000);
request("/api/profile").then((profile) => {
  renderProfile(profile);
  if (profile.demo) diagnose({ sample: true });
}).catch(() => {
  $("workspace-mode").textContent = "PCとの接続を確認";
  $("pair-unavailable").textContent = "接続情報を取得できません。アプリが起動しているか確認してください。";
});
