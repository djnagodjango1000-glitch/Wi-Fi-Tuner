"use strict";

let tuningEnabled = false;
let tuningRequest = false;
let tuningRefreshing = false;
let tuningStatus;

function renderTuningAvailability(profile) {
  tuningEnabled = profile.autoTune;
  $("auto-tune-controls").hidden = !tuningEnabled;
  const availability = $("auto-tune-availability");
  availability.hidden = tuningEnabled;
  availability.textContent = profile.demo
    ? "Windows版では、AX23VとUSB接続したPixel 6aで帯域幅を自動測定できます。"
    : "自動チューニングにはWindows PCをAX23Vに有線で接続してください。";
  refreshTuningStatus();
}

function tuneWidthLabel(value) {
  return value === "auto" ? "20/40 MHz（自動）" : value + " MHz";
}

function renderTuningStatus(status) {
  tuningStatus = status;
  const busy = status.busy || tuningRequest;
  $("tune-open").disabled = busy;
  $("tune-check").disabled = busy || !status.browser;
  $("tune-run").disabled = busy;
  $("auto-tune-status").textContent = status.message;
  $("auto-tune-form").hidden = status.phase !== "ready" || status.recovery;
  $("tune-stop").hidden = status.phase !== "running";
  $("tune-stop").disabled = tuningRequest;
  $("tune-restore").hidden = !status.recovery || status.busy;
  $("tune-restore").disabled = !status.browser || tuningRequest;
  const candidates = $("auto-tune-candidates");
  candidates.hidden = !status.baseline;
  if (!candidates.hidden) {
    const options = status.options?.map(tuneWidthLabel).join("、");
    candidates.textContent = `基準の幅 ${tuneWidthLabel(status.baseline)} · チャネル ${settingLabel(status.channel, " ch")}` +
      (options ? ` · 試す幅 ${options}` : "");
  }
}

async function refreshTuningStatus() {
  if (!tuningEnabled || !$("auto-tune").open || tuningRefreshing || tuningRequest) return;
  tuningRefreshing = true;
  try {
    renderTuningStatus(await request("/api/tuning"));
  } catch {
    $("auto-tune-status").textContent = "自動チューニングの状態を取得できません。";
  } finally {
    tuningRefreshing = false;
  }
}

async function requestTuning(action, data) {
  if (tuningRequest) return;
  tuningRequest = true;
  if (tuningStatus) renderTuningStatus(tuningStatus);
  try {
    await request("/api/tuning/" + action, {
      method: "POST",
      headers: { "X-WiFi-Console": "1", "Content-Type": "application/json" },
      body: data && JSON.stringify(data),
    });
  } catch {
    tuningRequest = false;
    if (tuningStatus) renderTuningStatus(tuningStatus);
    $("auto-tune-status").textContent = "操作を開始できません。管理用ブラウザやUSB測定の利用状況を確認してください。";
    return;
  }
  tuningRequest = false;
  await refreshTuningStatus();
}

$("auto-tune").addEventListener("toggle", refreshTuningStatus);
for (const action of ["open", "check", "stop", "restore"]) {
  $("tune-" + action).addEventListener("click", () => requestTuning(action));
}
$("auto-tune-form").addEventListener("submit", (event) => {
  event.preventDefault();
  const fields = new FormData(event.target);
  requestTuning("run", { place: fields.get("place"), approved: fields.has("approved") });
});
setInterval(() => { if (!document.hidden) refreshTuningStatus(); }, 1600);
