// Suggestions under the search box. The only script of the console: without
// it the form still opens the search page. Text is set with textContent,
// never as HTML.
"use strict";
(() => {
  const WAIT = 180; // ms without a key before asking
  let boxes = 0;

  const attach = (input) => {
    const id = "suggest-" + ++boxes;
    const list = document.createElement("ul");
    list.id = id;
    list.className = "suggest";
    list.hidden = true;
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", input.placeholder);
    const status = document.createElement("span");
    status.className = "sr-only";
    status.setAttribute("role", "status");
    // Outside the label: a click on a suggestion must not go to the field.
    const holder = document.createElement("div");
    holder.className = "suggest-holder";
    const label = input.closest("label");
    label.before(holder);
    holder.append(label, list, status);

    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-controls", id);
    input.setAttribute("aria-expanded", "false");

    let timer, request, current = -1;
    const options = () => list.querySelectorAll("[role=option]");

    const close = () => {
      clearTimeout(timer);
      if (request) request.abort();
      list.hidden = true;
      current = -1;
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
    };

    const select = (i) => {
      const all = options();
      if (!all.length) return;
      current = i < -1 ? all.length - 1 : i >= all.length ? -1 : i; // -1: back in the field
      all.forEach((o, n) => o.setAttribute("aria-selected", String(n === current)));
      if (current < 0) {
        input.removeAttribute("aria-activedescendant");
        return;
      }
      input.setAttribute("aria-activedescendant", all[current].id);
      all[current].scrollIntoView({ block: "nearest" });
    };

    // The list may be wider than the field: slide it left rather than let it
    // pass the right edge of the window.
    const place = () => {
      if (list.hidden) return;
      list.style.left = "0";
      const over = list.getBoundingClientRect().right + 16 - document.documentElement.clientWidth;
      if (over > 0) list.style.left = -Math.min(over, Math.max(0, holder.getBoundingClientRect().left)) + "px";
    };

    const show = (data) => {
      list.replaceChildren();
      current = -1;
      input.removeAttribute("aria-activedescendant");
      data.items.forEach((item, n) => {
        const li = document.createElement("li");
        li.setAttribute("role", "presentation");
        const a = document.createElement("a");
        a.id = id + "-" + n;
        a.href = item.url;
        a.tabIndex = -1;
        a.setAttribute("role", "option");
        a.setAttribute("aria-selected", "false");
        for (const [name, text] of [["suggest-kind", item.kind], ["suggest-label", item.label], ["suggest-sub", item.sub]]) {
          const span = document.createElement("span");
          span.className = name;
          span.textContent = text || "";
          a.append(span, " ");
        }
        li.append(a);
        list.append(li);
      });
      if (!data.items.length) {
        const li = document.createElement("li");
        li.className = "suggest-none";
        li.setAttribute("role", "presentation");
        li.textContent = data.status;
        list.append(li);
      }
      status.textContent = data.status;
      list.hidden = !data.status;
      place();
      input.setAttribute("aria-expanded", String(data.items.length > 0));
    };

    const ask = async () => {
      if (request) request.abort();
      const mine = (request = new AbortController());
      try {
        const res = await fetch(input.form.action + "/suggestions?q=" + encodeURIComponent(input.value.trim()), {
          signal: mine.signal, redirect: "error", headers: { Accept: "application/json" },
        });
        if (!res.ok) throw new Error(res.status);
        const data = await res.json();
        if (mine === request && !mine.signal.aborted) show(data);
      } catch {
        if (mine === request) close(); // the search page still works
      }
    };

    input.addEventListener("input", () => {
      clearTimeout(timer);
      if (input.value.trim().length < 2) return close();
      timer = setTimeout(ask, WAIT);
    });
    input.addEventListener("keydown", (e) => {
      if (e.isComposing) return;
      if (e.key === "ArrowDown" && list.hidden && input.value.trim().length >= 2) {
        e.preventDefault();
        ask();
      } else if (list.hidden) {
        return;
      } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        select(current + (e.key === "ArrowDown" ? 1 : -1));
      } else if (e.key === "Enter" && current >= 0) {
        e.preventDefault();
        options()[current].click();
      } else if (e.key === "Escape") {
        e.preventDefault();
        close();
      }
    });
    holder.addEventListener("focusout", (e) => {
      if (!holder.contains(e.relatedTarget)) close();
    });
    window.addEventListener("resize", place);
    // Keep the focus in the field while the mouse is on the list.
    list.addEventListener("mousedown", (e) => e.preventDefault());
  };

  document.querySelectorAll("input[data-suggest]").forEach(attach);
})();
