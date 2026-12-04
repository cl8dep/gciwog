// Live updates: while the page shows something active, refetch it and swap the
// content. Folded log sections stay folded and the log box keeps its scroll,
// following the tail when it was at the bottom.
(function () {
  const POLL_MS = 2000;

  const logBox = () => document.querySelector(".job-log");
  const atBottom = (el) => el.scrollHeight - el.scrollTop - el.clientHeight < 24;

  function fold(header, closed) {
    const body = document.querySelector(`[data-section-body="${CSS.escape(header.dataset.section)}"]`);
    if (body) body.hidden = closed;
    header.classList.toggle("closed", closed);
    const use = header.querySelector("svg.arrow use");
    if (use) use.setAttribute("href", use.getAttribute("href").replace(/#.*/, closed ? "#chevron-lg-right" : "#chevron-lg-down"));
  }

  async function tick() {
    const live = document.getElementById("live");
    if (!live || live.dataset.active !== "true") return;

    const log = logBox();
    const follow = log && atBottom(log);
    const scrollTop = log ? log.scrollTop : 0;
    const folded = [...document.querySelectorAll(".job-log-line-header.closed")].map((h) => h.dataset.section);

    try {
      const res = await fetch(location.href);
      if (res.ok) {
        const doc = new DOMParser().parseFromString(await res.text(), "text/html");
        const next = doc.getElementById("live");
        if (next) {
          const pageScroll = window.scrollY;
          live.replaceWith(next);
          folded.forEach((name) => {
            const h = next.querySelector(`.job-log-line-header[data-section="${CSS.escape(name)}"]`);
            if (h) fold(h, true);
          });
          const nextLog = logBox();
          if (nextLog) nextLog.scrollTop = follow ? nextLog.scrollHeight : scrollTop;
          window.scrollTo(0, pageScroll);
        }
      }
    } catch (_) {
      // Network hiccup: try again on the next tick.
    }
    setTimeout(tick, POLL_MS);
  }

  // Sidebar sections fold like GitLab's and remember it across pages.
  function foldNav(btn, closed) {
    document.getElementById(btn.getAttribute("aria-controls")).hidden = closed;
    btn.setAttribute("aria-expanded", String(!closed));
    const use = btn.querySelector(".js-nav-chevron use");
    use.setAttribute("href", use.getAttribute("href").replace(/#.*/, closed ? "#chevron-right" : "#chevron-down"));
    localStorage.setItem(`nav-${btn.dataset.toggleSection}`, closed ? "closed" : "open");
  }
  document.querySelectorAll("[data-toggle-section]").forEach((btn) => {
    if (localStorage.getItem(`nav-${btn.dataset.toggleSection}`) === "closed") foldNav(btn, true);
  });

  document.addEventListener("click", (e) => {
    const nav = e.target.closest("[data-toggle-section]");
    if (nav) {
      foldNav(nav, nav.getAttribute("aria-expanded") === "true");
      return;
    }
    const header = e.target.closest(".job-log-line-header");
    if (header && !e.target.closest("a")) {
      fold(header, !header.classList.contains("closed"));
      return;
    }
    const btn = e.target.closest("[data-scroll]");
    const log = logBox();
    if (btn && log) log.scrollTo({ top: btn.dataset.scroll === "top" ? 0 : log.scrollHeight, behavior: "smooth" });
  });

  document.addEventListener("submit", (e) => {
    const msg = e.target.dataset.confirm;
    if (msg && !confirm(msg)) e.preventDefault();
  });

  // A running job opens at the tail of its log, like GitLab.
  const log = logBox();
  if (log && log.dataset.follow === "true") log.scrollTop = log.scrollHeight;

  setTimeout(tick, POLL_MS);
})();
