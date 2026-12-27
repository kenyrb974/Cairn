// Shows the notifications, even when the application is closed. It keeps no
// page and answers no request: what a customer sees always comes from the
// portal itself.
"use strict";
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

self.addEventListener("push", (e) => {
  let m = {};
  try { m = e.data.json(); } catch { /* still show something: iPhones ask for it */ }
  const work = [self.registration.showNotification(m.title || self.location.hostname, {
    body: m.body || "", tag: m.tag || undefined, renotify: Boolean(m.tag), lang: m.lang, icon: m.icon, badge: m.badge, data: { url: m.url },
  })];
  if (self.navigator.setAppBadge && m.unread) work.push(self.navigator.setAppBadge(m.unread).catch(() => {}));
  e.waitUntil(Promise.all(work));
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const to = new URL((e.notification.data && e.notification.data.url) || "/notifications", self.location.origin);
  if (to.origin !== self.location.origin) return;
  e.waitUntil((async () => {
    for (const c of await self.clients.matchAll({ type: "window", includeUncontrolled: true })) {
      try {
        await c.focus();
        await c.navigate(to.href);
        return;
      } catch { /* that window cannot be moved: open another */ }
    }
    await self.clients.openWindow(to.href);
  })());
});
