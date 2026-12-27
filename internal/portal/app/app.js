// The portal as an application: the only script of the portal, and only when
// the hoster offers the application. It installs, asks the phone for the
// right to notify, and hands the subscription to an ordinary form. Every
// text is in the page already, hidden.
"use strict";
(() => {
  // The number on the icon follows what is still unread.
  const unread = Number(document.body.dataset.unread || 0);
  if (navigator.setAppBadge) {
    (unread ? navigator.setAppBadge(unread) : navigator.clearAppBadge()).catch(() => {});
  }

  if (!document.getElementById("app-install")) return;
  const show = (id) => { const e = document.getElementById(id); if (e) e.hidden = false; };
  const hide = (id) => { const e = document.getElementById(id); if (e) e.hidden = true; };

  const installed = navigator.standalone === true || matchMedia("(display-mode: standalone)").matches;
  // An iPad says it is a Mac.
  const apple = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);
  if (installed) {
    show("app-installed");
    hide("app-install");
  }

  window.addEventListener("beforeinstallprompt", (e) => {
    e.preventDefault();
    const button = document.getElementById("app-install-now");
    if (!button) return;
    button.hidden = false;
    button.onclick = () => { button.hidden = true; e.prompt(); };
  });

  const form = document.getElementById("app-subscribe");
  if (!form) return;
  if (apple && !installed) return show("app-first");
  if (!("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)) return show("app-unsupported");
  if (Notification.permission === "denied") return show("app-denied");
  form.hidden = false;

  const bytes = (text) => Uint8Array.from(atob(text.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const button = form.querySelector("button");
    button.disabled = true;
    hide("app-failed");
    try {
      const answer = await Notification.requestPermission();
      if (answer !== "granted") {
        if (answer === "denied") { form.hidden = true; show("app-denied"); }
        return;
      }
      await navigator.serviceWorker.register("/service-worker.js");
      const worker = await navigator.serviceWorker.ready;
      // Always a new one: the former may belong to another account.
      const old = await worker.pushManager.getSubscription();
      if (old) await old.unsubscribe();
      const sub = (await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: bytes(form.dataset.key) })).toJSON();
      form.elements.endpoint.value = sub.endpoint;
      form.elements.p256dh.value = sub.keys.p256dh;
      form.elements.auth.value = sub.keys.auth;
      form.submit();
    } catch (err) {
      console.error(err);
      show("app-failed");
    } finally {
      button.disabled = false;
    }
  });
})();
