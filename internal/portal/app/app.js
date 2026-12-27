// The portal as an application: the only script of the portal, and only when
// the hoster offers the application. It installs, asks the phone for the
// right to notify or to recognise its owner, and hands the answer to an
// ordinary form. Every text is in the page already, hidden.
"use strict";
(() => {
  // The number on the icon follows what is still unread.
  const unread = Number(document.body.dataset.unread || 0);
  if (navigator.setAppBadge && "unread" in document.body.dataset) {
    (unread ? navigator.setAppBadge(unread) : navigator.clearAppBadge()).catch(() => {});
  }

  const show = (id) => { const e = document.getElementById(id); if (e) e.hidden = false; };
  const hide = (id) => { const e = document.getElementById(id); if (e) e.hidden = true; };

  const installed = navigator.standalone === true || matchMedia("(display-mode: standalone)").matches;
  // An iPad says it is a Mac.
  const apple = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);
  const onPhone = installed && (apple || /Android/.test(navigator.userAgent)) && !!window.PublicKeyCredential;

  const bytes = (text) => Uint8Array.from(atob(text.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
  const text = (buffer) => btoa(String.fromCharCode(...new Uint8Array(buffer))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

  // Opening again with what the phone knows of its owner.
  const unlock = document.getElementById("app-unlock");
  if (unlock && onPhone) {
    unlock.hidden = false;
    let busy = false;
    const open = async () => {
      if (busy) return;
      busy = true;
      try {
        const key = await navigator.credentials.get({ publicKey: {
          challenge: bytes(unlock.elements.challenge.value), userVerification: "required", timeout: 60000,
          allowCredentials: [{ type: "public-key", id: bytes(unlock.dataset.credential), transports: ["internal"] }],
        } });
        unlock.elements.id.value = text(key.rawId);
        unlock.elements.client.value = text(key.response.clientDataJSON);
        unlock.elements.data.value = text(key.response.authenticatorData);
        unlock.elements.signature.value = text(key.response.signature);
        unlock.submit();
      } catch (err) {
        console.info(err.name); // cancelled, most often: the button stays
      } finally {
        busy = false;
      }
    };
    unlock.addEventListener("submit", (e) => { e.preventDefault(); open(); });
    if ("auto" in unlock.dataset) open();
  }

  if (!document.getElementById("app-install")) return;
  if (installed) {
    show("app-installed");
    hide("app-install");
  }

  const ready = document.getElementById("app-lock-on");
  if (ready && onPhone) {
    hide("app-lock-first");
    PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable().then((yes) => show(yes ? "app-lock-on" : "app-lock-unsupported"), () => show("app-lock-unsupported"));
    const lock = document.getElementById("app-lock");
    lock?.addEventListener("submit", async (e) => {
      e.preventDefault();
      const button = lock.querySelector("button");
      button.disabled = true;
      hide("app-lock-failed");
      try {
        const key = await navigator.credentials.create({ publicKey: {
          challenge: bytes(lock.elements.challenge.value), rp: { name: lock.dataset.site }, timeout: 60000, attestation: "none",
          user: { id: bytes(lock.dataset.user), name: lock.dataset.name, displayName: lock.dataset.name },
          pubKeyCredParams: [{ type: "public-key", alg: -7 }],
          authenticatorSelection: { authenticatorAttachment: "platform", residentKey: "discouraged", userVerification: "required" },
        } });
        lock.elements.client.value = text(key.response.clientDataJSON);
        lock.elements.data.value = text(key.response.getAuthenticatorData());
        lock.submit();
      } catch (err) {
        console.info(err.name);
        show("app-lock-failed");
      } finally {
        button.disabled = false;
      }
    });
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
