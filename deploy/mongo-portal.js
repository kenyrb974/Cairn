// Creates (or updates) the MongoDB user of the customer portal. It can read
// what the pages show and write its own collections, nothing else: not the
// inventories, the ledger, the bank, the console accounts nor their tokens.
// Start the console of the same version once before: it prepares portal_index.
//
// Run it once as a MongoDB administrator:
//   read -rs CAIRN_PORTAL_MONGO_PASSWORD; export CAIRN_PORTAL_MONGO_PASSWORD   # not in the history of the shell
//   mongosh "mongodb://root@localhost:27017/admin" deploy/mongo-portal.js
const password = process.env.CAIRN_PORTAL_MONGO_PASSWORD;
if (!password) {
  throw new Error("CAIRN_PORTAL_MONGO_PASSWORD is empty");
}
const name = process.env.CAIRN_MONGO_DATABASE || "cairn";
const cairn = db.getSiblingDB(name);
const on = (collection, ...actions) => ({ resource: { db: name, collection }, actions });
const privileges = [
  on("portal_index", "find"),
  on("status_page", "find"),
  on("status_notices", "find"),
  on("portal_settings", "find"),
  on("portal_pages", "find"),
  on("portal_notices", "find"),
  on("portal_usage", "find"),
  on("portal_tickets", "find"),
  on("meta", "find"),
  on("audit", "insert"),
  on("portal_accounts", "find", "insert", "update"),
  on("portal_accesses", "find", "insert", "update"),
  on("portal_invites", "find", "insert", "update"),
  on("portal_tokens", "find", "insert", "update"),
  on("portal_entries", "find", "insert"),
  on("portal_events", "find", "insert"),
  on("portal_requests", "find", "insert", "update"),
  on("portal_handovers", "find", "insert", "update"),
  on("portal_sessions", "find", "insert", "update", "remove"),
];
if (cairn.getRole("cairnPortal")) {
  cairn.updateRole("cairnPortal", { privileges, roles: [] });
} else {
  cairn.createRole({ role: "cairnPortal", privileges, roles: [] });
}
if (cairn.getUser("cairn_portal")) {
  cairn.updateUser("cairn_portal", { pwd: password, roles: ["cairnPortal"] });
} else {
  cairn.createUser({ user: "cairn_portal", pwd: password, roles: ["cairnPortal"] });
}
