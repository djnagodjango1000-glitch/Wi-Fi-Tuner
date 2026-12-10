"use strict";

const minimumSamples = 3;
const maximumSamples = 5;
const closeScore = 5;
const scoringWeights = {
  balanced: { speed: .50, latency: .30, replies: .20 },
  stable: { speed: .25, latency: .40, replies: .35 },
  speed: { speed: .75, latency: .15, replies: .10 },
};
let recommendationRows = [];
let selectedScope = "";
let selectedBand = "";

function candidateKey(setting) {
  return [setting.band, setting.channel, setting.width].join("/");
}

function isKnownSetting(row) {
  const options = wifiOptions[row.band];
  return options?.channels.includes(row.channel) && options.widths.includes(row.width);
}

function typicalValue(samples, field) {
  const values = samples.map((row) => row[field]).sort((a, b) => a - b);
  const middle = Math.floor(values.length / 2);
  return values.length % 2 ? values[middle] : (values[middle - 1] + values[middle]) / 2;
}

function evaluateCandidates(records, priority) {
  const groups = new Map();
  for (const row of records) {
    if (!isKnownSetting(row)) continue;
    const key = candidateKey(row);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(row);
  }
  const candidates = Array.from(groups.values(), (records) => {
    const samples = records.slice(0, maximumSamples);
    const { band, channel, width } = samples[0];
    return {
      band, channel, width,
      count: samples.length,
      total: records.length,
      down: typicalValue(samples, "down"),
      up: typicalValue(samples, "up"),
      latency: typicalValue(samples, "latencyP95"),
      replies: samples.reduce((total, row) => total + row.replies, 0) / (9 * samples.length),
    };
  });
  const comparable = candidates.filter((candidate) => candidate.count >= minimumSamples);
  if (comparable.length < 2) return candidates;

  const bestDown = Math.max(...comparable.map((candidate) => candidate.down));
  const bestUp = Math.max(...comparable.map((candidate) => candidate.up));
  const bestLatency = Math.max(2, Math.min(...comparable.map((candidate) => candidate.latency)));
  const weights = scoringWeights[priority];
  for (const candidate of comparable) {
    const speed = .7 * candidate.down / bestDown + .3 * candidate.up / bestUp;
    const latency = bestLatency / Math.max(2, candidate.latency);
    candidate.score = 100 * (weights.speed * speed + weights.latency * latency + weights.replies * candidate.replies);
  }
  return candidates.sort((a, b) => (b.score ?? -1) - (a.score ?? -1));
}

function nextMeasurement(candidates) {
  const partial = candidates.find((candidate) => candidate.count < minimumSamples);
  if (partial) return `${wifiLabel(partial)} をあと ${minimumSamples - partial.count} 回測ると比較に加えられます。`;
  const base = candidates[0];
  if (!base) return "";
  const used = new Set(candidates.map(candidateKey));
  const widths = base.band === "2.4 GHz" ? ["20", "40", "auto"] : ["80", "40", "20", "auto"];
  const channels = base.band === "2.4 GHz" ? ["1", "6", "11", "auto"] : ["36", "40", "44", "48", "auto"];
  const variations = [
    ...widths.map((width) => ({ ...base, width })),
    ...channels.map((channel) => ({ ...base, channel })),
  ];
  const next = variations.find((candidate) => !used.has(candidateKey(candidate)));
  return next ? `次に試すなら ${wifiLabel(next)}。比較元の ${wifiLabel(base)} から1項目を変えて測ります。` : "";
}

function updateRecommendation(records) {
  recommendationRows = records;
  const groups = new Map();
  for (const row of records) {
    const key = measurementScope(row);
    if (!groups.has(key)) groups.set(key, row);
  }
  const select = $("recommend-scope");
  select.replaceChildren();
  for (const [key, row] of groups) {
    select.add(new Option(`${row.device} · ${row.place}`, key));
  }
  const newestKnown = records.find(isKnownSetting);
  if (groups.has(selectedScope)) {
    select.value = selectedScope;
  } else if (newestKnown) {
    select.value = measurementScope(newestKnown);
  } else if (!groups.size) {
    select.add(new Option("測定記録がありません", ""));
  }
  select.disabled = !groups.size;
  renderRecommendation();
}

function renderRecommendation() {
  const scope = $("recommend-scope").value;
  const matching = recommendationRows.filter((row) => measurementScope(row) === scope);
  const band = selectedBand || matching.find(isKnownSetting)?.band || "all";
  $("recommend-band").value = band;
  const candidates = evaluateCandidates(matching.filter((row) => band === "all" || row.band === band), $("recommend-priority").value);
  const [first, second] = candidates;
  const ranked = first?.score !== undefined;
  const close = ranked && first.score - second.score < closeScore;
  const title = $("recommend-result-title");
  const detail = $("recommend-result-detail");
  const next = $("recommend-next");
  const result = title.parentElement;
  result.classList.toggle("has-winner", ranked && !close);
  if (!first) {
    title.textContent = "判定に必要な測定を確認";
    detail.textContent = "端末測定で、接続帯域・チャネル・帯域幅を記録してください。比較する帯域も確認できます。";
  } else if (!ranked) {
    title.textContent = "比較するために追加測定が必要です";
    detail.textContent = "同じ端末・場所で、設定の異なる2候補をそれぞれ3回測ると順位が出ます。";
  } else if (close) {
    title.textContent = "上位候補の差が小さいです";
    detail.textContent = `${wifiLabel(first)} と ${wifiLabel(second)} が僅差です。同じ場所で時間帯を変えて測り直してください。`;
  } else {
    title.textContent = wifiLabel(first);
    detail.textContent = `測定した候補でのおすすめ。下り ${decimal.format(first.down)} Mbps、上り ${decimal.format(first.up)} Mbps、応答の95%値 ${decimal.format(first.latency)} ms。`;
  }
  next.textContent = close ? "" : nextMeasurement(candidates);
  next.hidden = !next.textContent;

  const tbody = $("recommend-rows");
  tbody.replaceChildren();
  $("recommend-table-section").hidden = !candidates.length;
  for (const candidate of candidates) {
    const row = document.createElement("tr");
    if (ranked && !close && candidate === first) row.className = "recommended-row";
    const score = candidate.score;
    const count = candidate.total > candidate.count ? `${candidate.count}回 / 全${candidate.total}回` : `${candidate.count}回`;
    row.append(
      recommendationCell(wifiLabel(candidate), ranked && !close && candidate === first ? "おすすめ" : ""),
      recommendationCell(count),
      recommendationCell(`${decimal.format(candidate.down)} / ${decimal.format(candidate.up)} Mbps`),
      recommendationCell(decimal.format(candidate.latency) + " ms"),
      recommendationCell(decimal.format(candidate.replies * 100) + "%"),
      recommendationCell(score === undefined ? "—" : decimal.format(score) + " / 100"),
    );
    tbody.append(row);
  }
}

function recommendationCell(value, detail) {
  const cell = element("td", value);
  if (detail) cell.append(element("small", detail));
  return cell;
}

$("recommend-scope").addEventListener("change", (event) => {
  selectedScope = event.target.value;
  selectedBand = "";
  renderRecommendation();
});
$("recommend-band").addEventListener("change", (event) => {
  selectedBand = event.target.value;
  renderRecommendation();
});
$("recommend-priority").addEventListener("change", renderRecommendation);
