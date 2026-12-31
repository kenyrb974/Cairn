// Creates (or updates) the MongoDB user of the console so that it can add to
// the audit log and to the ledger, but neither change nor delete a line of
// them. Optional: a plain readWrite user works too, without this protection.
// Cairn must have started once with its usual account: it makes the indexes.
// Run this again when a new version asks for it: it may have new collections.
//
// Run it as a MongoDB administrator (docs/MONGODB.md):
//   read -rs CAIRN_RESTORE_MONGO_PASSWORD; export CAIRN_RESTORE_MONGO_PASSWORD   # not in the history of the shell
//   mongosh "mongodb://root@localhost:27017/admin" deploy/mongo-console.js
// Restoring a backup replaces everything, these two included: it needs the
// other user made here, "cairn_restore", whose password stays off this server.
const name = process.env.CAIRN_MONGO_DATABASE || "cairn";
const cairn = db.getSiblingDB(name);
const on = (collection, ...actions) => ({ resource: { db: name, collection }, actions });

// Read and add: everywhere.
const everywhere = ["find", "insert", "createCollection", "listIndexes", "listCollections", "collStats"];
// Change and delete: these only. An index counts, it can make lines expire.
const change = ["update", "remove", "createIndex", "dropIndex"];
const changed = [
  "agents", "ai_usage", "alerts_open", "api_tokens", "automation_flows", "automation_memory",
  "automation_rules", "automation_runs", "backup_checks", "bank_txs", "bill_skips", "bills", "cloudflare_accounts",
  "console_sessions", "expiries", "exports", "extension_data", "extension_events", "extension_objects",
  "extension_proposals", "extension_status", "extensions", "growth_marks", "host_links", "incident_files",
  "inventories", "jobs", "machine_stops", "meta", "metrics_hours", "metrics_now", "metrics_recent", "netguard_links", "netguard_nodes", "portal_accesses",
  "portal_accounts", "portal_entries", "portal_events", "portal_handovers", "portal_index", "portal_invites",
  "portal_notices", "portal_pages", "portal_requests", "portal_sessions", "portal_settings", "portal_tickets", "portal_tokens",
  "portal_usage", "receivables", "restore_tests", "room_marks", "runbook_uses", "runbooks", "settings", "sla_commitments",
  "sla_exclusions", "status_components", "status_notices", "status_page", "status_periods", "status_times", "task_reports",
  "task_runs", "transfers", "users",
];
const appendOnly = ["audit", "ledger"];
// The copy of a restore test, erased when it ends (docs/RESTORE.md).
const trial = "essai_restauration_";

if (!cairn.getUser("cairn")) {
  throw new Error(`no user "cairn" in the database ${name}: see docs/INSTALL.md`);
}
if (!cairn.meta.findOne({ _id: "schema" })) {
  throw new Error("start Cairn once first: this database is empty");
}

const privileges = [
  on("", ...everywhere),
  ...changed.map((c) => on(c, ...change)),
  ...[...changed, ...appendOnly].map((c) => on(trial + c, ...change, "dropCollection")),
];
if (cairn.getRole("cairnConsole")) {
  cairn.updateRole("cairnConsole", { privileges, roles: [] });
} else {
  cairn.createRole({ role: "cairnConsole", privileges, roles: [] });
}

const restore = process.env.CAIRN_RESTORE_MONGO_PASSWORD;
if (cairn.getUser("cairn_restore")) {
  if (restore) {
    cairn.updateUser("cairn_restore", { pwd: restore });
  }
} else if (restore) {
  cairn.createUser({ user: "cairn_restore", pwd: restore, roles: [{ role: "readWrite", db: name }] });
} else {
  throw new Error("CAIRN_RESTORE_MONGO_PASSWORD is empty: without that user, no backup could be restored");
}
// Last: until here, the user "cairn" keeps the rights it had.
cairn.updateUser("cairn", { roles: ["cairnConsole"] });
print("cairn: the audit log and the ledger can only grow. cairn_restore: to restore a backup.");
