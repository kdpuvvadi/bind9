"use strict";

// Zone records: client-side filter by text and type.
function initRecordFilter() {
  const table = document.getElementById("records");
  if (!table) return;
  const text = document.getElementById("record-filter");
  const type = document.getElementById("record-type");
  const count = document.getElementById("record-count");
  const rows = Array.from(table.tBodies[0].rows);

  const apply = () => {
    const q = text.value.trim().toLowerCase();
    const t = type.value;
    let shown = 0;
    for (const row of rows) {
      const ok = (!t || row.dataset.type === t) && (!q || row.textContent.toLowerCase().includes(q));
      row.hidden = !ok;
      if (ok) shown++;
    }
    count.textContent = `${shown} of ${rows.length}`;
  };
  text.addEventListener("input", apply);
  type.addEventListener("change", apply);
  apply();
}

// Query log: live tail over Server-Sent Events, honouring the current filters.
function initLiveTail() {
  const form = document.getElementById("query-filter");
  const toggle = document.getElementById("live-toggle");
  const status = document.getElementById("live-status");
  if (!form || !toggle) return;

  let source = null;

  const disconnect = () => {
    if (source) source.close();
    source = null;
    status.textContent = "";
  };

  const connect = () => {
    disconnect();
    if (!toggle.checked) return;
    const params = new URLSearchParams(new FormData(form));
    source = new EventSource("/queries/stream?" + params);
    source.onopen = () => (status.textContent = "● live");
    source.onerror = () => (status.textContent = "reconnecting…");
    source.addEventListener("query", (ev) => {
      const body = document.getElementById("query-body");
      const section = document.getElementById("query-rows");
      if (!body) return;
      body.querySelector("tr.empty")?.remove();
      body.insertAdjacentHTML("afterbegin", ev.data);
      body.firstElementChild?.classList.add("fresh");
      const limit = parseInt(section?.dataset.limit || "200", 10);
      while (body.rows.length > limit) body.deleteRow(-1);
    });
  };

  toggle.addEventListener("change", connect);
  document.body.addEventListener("htmx:afterSwap", (ev) => {
    if (ev.detail.target.id === "query-rows" || ev.target.id === "query-rows") connect();
  });
  window.addEventListener("beforeunload", disconnect);
  connect();
}

document.addEventListener("DOMContentLoaded", () => {
  initRecordFilter();
  initLiveTail();
});
