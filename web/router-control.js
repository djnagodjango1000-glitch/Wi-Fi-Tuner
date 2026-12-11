(function controlRouter(action, expectedHost, value = "", expectedChannel = "") {
  if (location.hostname !== expectedHost || !["http:", "https:"].includes(location.protocol)) return { error: "host" };
  const model = /Archer\s+AX23V\s+v1\.0\b/i.test(document.body.innerText);
  if (action === "model") return { model };
  const visible = (node) => node && node.getClientRects().length > 0 &&
    getComputedStyle(node).visibility === "visible";
  const enabled = (node) => node && !node.closest(".disabled, [disabled], [aria-disabled='true']");
  const text = (node) => node?.textContent.normalize("NFKC").replace(/\s+/g, "").replace(/[：:]$/, "") || "";
  const one = (nodes) => nodes.length === 1 ? nodes[0] : null;
  const exact = (selector, label) => [...document.querySelectorAll(selector)].filter((node) => visible(node) && text(node) === label);
  const normalizeWidth = (value) => {
    const normalized = value.normalize("NFKC").replace(/\s+/g, "").toLowerCase();
    return { "20/40mhz": "auto", "自動": "auto", "20mhz": "20", "40mhz": "40" }[normalized] || "";
  };
  const normalizeChannel = (value) => {
    const normalized = value.normalize("NFKC").replace(/\s+/g, "");
    if (/^自動(?:\(現在[:：]\d+\))?$/.test(normalized)) return "auto";
    return /^(?:[1-9]|1[0-3])$/.test(normalized) ? normalized : "";
  };
  const widget = (selector, labels) => one([...document.querySelectorAll(selector)].filter((node) =>
    visible(node) && [...node.querySelectorAll("label.widget-fieldlabel")].some((label) => labels.includes(text(label)))));
  const width = widget("#channelwidth-2g, #channelwidth-2g-smartconnect", ["2.4GHzチャンネル幅", "2.4GHzチャネル幅", "チャンネル幅"]);
  const channel = widget("#channel-2g, #channel-2g-smartconnect", ["2.4GHzチャンネル", "2.4GHzチャネル", "チャンネル"]);
  const saveWidget = document.querySelector("#save-data");
  const current = (node) => {
    const field = node?.querySelector(".combobox-text");
    return field?.value ?? field?.textContent ?? "";
  };
  const ownOptions = (node) => [...node.querySelectorAll(".combobox-lists li.combobox-list")]
    .filter(enabled)
    .map((item) => normalizeWidth(item.querySelector("span.text")?.textContent || ""))
    .filter(Boolean);

  if (!width || !channel || !saveWidget) {
    if (action !== "navigate") return { error: "page" };
    const mark = "wirelessTunerNavigation";
    const visited = window[mark] ||= new Set();
    for (const [scope, label] of [["#navigator", "ワイヤレス設定"], ["#navigator", "ワイヤレス"], ["#main-menu", "詳細設定"]]) {
      if (visited.has(label)) continue;
      const links = exact(`${scope} a,${scope} span,${scope} div,${scope} button`, label)
        .filter((node) => ![...node.children].some((child) => text(child) === label));
      const target = one(links.filter(enabled));
      if (!target) continue;
      visited.add(label);
      target.click();
      break;
    }
    return { error: "page" };
  }

  const widthValue = normalizeWidth(current(width));
  const channelValue = normalizeChannel(current(channel));
  const toggle = one([...width.querySelectorAll("a.combobox-switch")].filter(visible));
  const options = [...new Set(ownOptions(width))];
  const snapshot = { width: widthValue, channel: channelValue, options, model };
  if (!widthValue || !channelValue || !enabled(toggle) || !options.includes(widthValue)) return { error: "controls" };
  if (action === "read" || action === "navigate") return snapshot;
  if (expectedChannel !== channelValue) return { error: "channel" };
  if (!options.includes(value)) return { error: "option" };

  const popup = document.querySelector("#global-combobox-options");
  if (action === "select") {
    if (value === widthValue) return snapshot;
    const visibleOptions = () => popup?.getAttribute("data-shown") === width.id
      ? [...popup.querySelectorAll("li.combobox-list label")].filter((node) => visible(node) && enabled(node))
      : [];
    if (!visibleOptions().length) toggle.click();
    const option = one(visibleOptions().filter((node) => normalizeWidth(node.querySelector("span.text")?.textContent || "") === value));
    if (!option) return { error: "option" };
    option.click();
    return { ...snapshot, width: normalizeWidth(current(width)) };
  }
  if (action === "save" && widthValue === value && visible(saveWidget) && enabled(saveWidget)) {
    const save = one(["保存", "保存する"].flatMap((label) => exact("#save-data button, #save-data a, #save-data span.button-text", label)
      .filter((node) => ![...node.children].some((child) => text(child) === label) && enabled(node))));
    if (save) {
      save.click();
      return snapshot;
    }
  }
  return { error: "controls" };
})
