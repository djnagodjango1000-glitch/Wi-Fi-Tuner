"use strict";

const $ = (id) => document.getElementById(id);
const decimal = new Intl.NumberFormat("ja-JP", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const moment = new Intl.DateTimeFormat("ja-JP", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

const wifiOptions = {
  "2.4 GHz": { widths: ["auto", "20", "40"], channels: ["auto", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13"] },
  "5 GHz": {
    widths: ["auto", "20", "40", "80"],
    channels: ["auto", "36", "40", "44", "48", "52", "56", "60", "64", "100", "104", "108", "112", "116", "120", "124", "128", "132", "136", "140", "144"],
  },
};

function measurementScope(row) {
  return JSON.stringify([row.device, row.place.normalize("NFKC").toLocaleLowerCase()]);
}

function settingLabel(value, unit) {
  return value === "auto" ? "自動" : value ? value + unit : "未記録";
}

function wifiLabel({ band, channel, width }) {
  return `${band} · ${settingLabel(channel, " ch")} · ${settingLabel(width, " MHz")}`;
}

function element(tag, content, className) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (content !== undefined) node.textContent = content;
  return node;
}

async function request(path, { timeout = 8_000, ...options } = {}) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  try {
    const response = await fetch(path, { cache: "no-store", ...options, signal: controller.signal });
    if (!response.ok) {
      const error = new Error("HTTP " + response.status);
      error.status = response.status;
      throw error;
    }
    const type = response.headers.get("Content-Type");
    if (type?.includes("application/json")) return await response.json();
    if (type?.includes("application/octet-stream")) return await response.arrayBuffer();
    return undefined;
  } finally {
    clearTimeout(timer);
  }
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
